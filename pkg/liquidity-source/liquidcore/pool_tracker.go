package liquidcore

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

var _ = pooltrack.RegisterFactoryCE0(DexType, NewPoolTracker)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}
}

func (t *PoolTracker) GetNewPoolState(ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, pool.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	logger.Infof("getting new state for pool %v", p.Address)
	defer logger.Infof("finished getting new state for pool %v", p.Address)

	var reserves struct {
		Reserve0 *uint256.Int
		Reserve1 *uint256.Int
	}

	token0, token1 := common.HexToAddress(p.Tokens[0].Address), common.HexToAddress(p.Tokens[1].Address)

	resp, err := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides).
		AddCall(&ethrpc.Call{
			ABI:    poolABI,
			Target: p.Address,
			Method: "getReserves",
		}, []any{&reserves}).
		TryBlockAndAggregate()
	if err != nil {
		logger.Errorf("failed to get reserves: %v", err)
		return p, err
	}

	// getReserves reverts while the venue is down: zero reserves keep the pool from quoting.
	if reserves.Reserve0 == nil || reserves.Reserve1 == nil {
		reserves.Reserve0, reserves.Reserve1 = new(uint256.Int), new(uint256.Int)
	}

	// An unscalable grid is empty, so that direction quotes nothing.
	points0, _ := ladder.SamplePointsU256(p, 0, reserves.Reserve0, reserves.Reserve1)
	points1, _ := ladder.SamplePointsU256(p, 1, reserves.Reserve1, reserves.Reserve0)
	ladders, err := t.probeQuotes(ctx, p.Address, overrides, resp.BlockNumber, token0, token1, points0, points1)
	if err != nil {
		logger.Errorf("failed to probe quotes: %v", err)
		return p, err
	}

	extraBytes, err := json.Marshal(ladder.Extra{Ladders: ladders})
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	p.BlockNumber = resp.BlockNumber.Uint64()
	p.Reserves = ladder.ZeroUnquotedReserves(entity.PoolReserves{reserves.Reserve0.Dec(), reserves.Reserve1.Dec()}, ladders)

	return p, nil
}

func (t *PoolTracker) probeQuotes(
	ctx context.Context,
	poolAddr string,
	overrides map[common.Address]gethclient.OverrideAccount,
	blockNumber *big.Int,
	token0, token1 common.Address,
	points0, points1 []*uint256.Int,
) ([2][]ladder.Point, error) {
	var amountsOut0, amountsOut1 []*uint256.Int

	req := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides).SetBlockNumber(blockNumber)
	if len(points0) > 0 {
		req.AddCall(&ethrpc.Call{
			ABI:    poolABI,
			Target: poolAddr,
			Method: "estimateSwapBatch",
			Params: []any{token0, token1, points0},
		}, []any{&amountsOut0})
	}
	if len(points1) > 0 {
		req.AddCall(&ethrpc.Call{
			ABI:    poolABI,
			Target: poolAddr,
			Method: "estimateSwapBatch",
			Params: []any{token1, token0, points1},
		}, []any{&amountsOut1})
	}
	if len(points0) == 0 && len(points1) == 0 {
		return [2][]ladder.Point{}, nil
	}
	if _, err := req.TryAggregate(); err != nil {
		return [2][]ladder.Point{}, err
	}

	return [2][]ladder.Point{
		ladder.CollectLadderU256(points0, amountsOut0),
		ladder.CollectLadderU256(points1, amountsOut1),
	}, nil
}
