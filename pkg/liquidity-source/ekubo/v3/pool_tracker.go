package ekubov3

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/kutils/klog"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/abis"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/pools"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
		dataFetcher:  NewDataFetchers(ethrpcClient, config),
	}
}

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
	dataFetcher  *dataFetchers
}

func (d *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	lg := klog.WithFields(ctx, klog.Fields{
		"dexId":       DexType,
		"poolAddress": p.Address,
	})
	lg.Infof("Start updating state, log count: %d", len(params.Logs))

	var err error

	var staticExtra StaticExtra
	if err = json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}

	ekuboPool, err := unmarshalPool([]byte(p.Extra), &staticExtra)
	if err != nil {
		return p, fmt.Errorf("unmarshalling extra: %w", err)
	}

	poolWithBlockNumber := &PoolWithBlockNumber{
		Pool:        ekuboPool,
		blockNumber: p.BlockNumber,
	}

	// Launch fees use the refresh block's timestamp even when there are no
	// launch-specific events. Refresh state and schedule together at one block.
	needRpcCall := len(params.Logs) == 0 || staticExtra.ExtensionType == ExtensionTypeZeroSeedLaunch
	if !needRpcCall {
		if err := d.applyLogs(params, poolWithBlockNumber); err != nil {
			lg.Errorf("apply log failed, falling back to RPC, error: %v", err)
			needRpcCall = true
		} else if activeTickOutsideTickBounds(poolWithBlockNumber.Pool) {
			lg.Infof("active tick left the fetched tick window, refetching over RPC")
			needRpcCall = true
		}
	}

	if needRpcCall {
		poolWithBlockNumber, err = d.forceUpdateState(ctx, staticExtra.PoolKey, overrides)
		if err != nil {
			return p, err
		}
	}

	extraBytes, err := json.Marshal(poolWithBlockNumber.GetState())
	if err != nil {
		return p, err
	}

	balances, err := poolWithBlockNumber.CalcBalances()
	if err != nil {
		return p, fmt.Errorf("calculating balances: %w", err)
	}

	p.Reserves = lo.Map(balances, func(v uint256.Int, _ int) string { return v.String() })
	p.Timestamp = time.Now().Unix()
	p.Extra = string(extraBytes)
	p.BlockNumber = poolWithBlockNumber.blockNumber

	lg.Infof("Finish updating state at block %d", p.BlockNumber)

	return p, nil
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return d.getNewPoolState(ctx, p, params, nil)
}

func (d *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return d.getNewPoolState(ctx, p, pool.GetNewPoolStateParams{
		Logs: params.Logs,
	}, params.Overrides)
}

func (d *PoolTracker) applyLogs(params pool.GetNewPoolStateParams, pool *PoolWithBlockNumber) error {
	logs := params.Logs

	for _, log := range logs {
		if log.Removed {
			return ErrReorg
		}
	}

	slices.SortFunc(logs, func(l, r types.Log) int {
		if l.BlockNumber == r.BlockNumber {
			return int(l.Index - r.Index)
		}
		return int(l.BlockNumber - r.BlockNumber)
	})

	for _, log := range logs {
		// pool.blockNumber means the state already includes every log up to and including that block: state
		// fetched over RPC at block N (on pool creation or fallback) already contains block N's events, and
		// PositionUpdated deltas are not idempotent, so re-applying them would double count liquidity.
		if log.BlockNumber <= pool.blockNumber {
			continue
		}

		var event pools.Event
		switch log.Address {
		case d.config.Core:
			if len(log.Topics) == 0 {
				event = pools.EventSwapped
			} else if log.Topics[0] == abis.PositionUpdatedEvent.ID {
				event = pools.EventPositionUpdated
			} else {
				continue
			}
		case d.config.Twamm.V1.Address, d.config.Twamm.V2.Address:
			if len(log.Topics) == 0 {
				event = pools.EventVirtualOrdersExecuted
			} else if log.Topics[0] == abis.OrderUpdatedEvent.ID {
				event = pools.EventOrderUpdated
			} else {
				continue
			}
		case d.config.BoostedFeesConcentrated:
			if len(log.Topics) == 0 {
				event = pools.EventFeesDonated
			} else if log.Topics[0] == abis.PoolBoostedEvent.ID {
				event = pools.EventPoolBoosted
			} else {
				continue
			}
		case d.config.Ve33:
			if len(log.Topics) > 0 && log.Topics[0] == abis.VoteWeightAppliedEvent.ID {
				event = pools.EventVoteWeightApplied
			} else {
				continue
			}
		default:
			continue
		}

		var blockTimestamp uint64
		if blockHeader, ok := params.BlockHeaders[log.BlockNumber]; ok {
			blockTimestamp = blockHeader.Timestamp
		}

		if err := pool.ApplyEvent(event, log.Data, blockTimestamp); err != nil {
			return fmt.Errorf("applying %v event: %w", event, err)
		}
	}

	pool.blockNumber = max(pool.blockNumber, logs[len(logs)-1].BlockNumber)

	pool.NewBlock()

	return nil
}

// activeTickOutsideTickBounds reports whether a concentrated liquidity pool's active tick has left the tick window its
// ticks were fetched for (see pools.ConcentratedPoolState.ActiveTickOutsideTickBounds). Logs only move the price; the
// window is refreshed by fetching the pool again.
func activeTickOutsideTickBounds(pool pools.Pool) bool {
	if ve33Pool, ok := pool.(*pools.Ve33Pool); ok {
		pool = ve33Pool.Pool
	}

	concentrated, ok := pool.(interface{ ActiveTickOutsideTickBounds() bool })
	return ok && concentrated.ActiveTickOutsideTickBounds()
}

func (d *PoolTracker) forceUpdateState(
	ctx context.Context,
	poolKey pools.AnyPoolKey,
	overrides map[common.Address]gethclient.OverrideAccount,
) (*PoolWithBlockNumber, error) {
	if poolKey.PoolKey == nil {
		return nil, fmt.Errorf("missing pool key")
	}

	poolAddress, err := poolKey.ToPoolAddress()
	if err != nil {
		return nil, fmt.Errorf("computing pool address: %w", err)
	}

	logger.WithFields(logger.Fields{
		"dexId":       DexType,
		"poolAddress": poolAddress,
	}).Info("update state from data fetcher")

	pools, err := d.dataFetcher.fetchPools(
		ctx,
		[]pools.AnyPoolKey{poolKey},
		overrides,
	)
	if err != nil {
		return nil, fmt.Errorf("fetching pool state: %w", err)
	}

	if len(pools) != 1 {
		return nil, fmt.Errorf("expected one refreshed pool, got %d", len(pools))
	}
	return &pools[0].PoolWithBlockNumber, nil
}
