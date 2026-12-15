package ambient

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolTracker struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
	stateTracker *StateTracker
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	return &PoolTracker{
		cfg:          cfg,
		ethrpcClient: ethrpcClient,
		stateTracker: NewStateTracker(ethrpcClient.GetETHClient(), cfg.SwapDex),
	}, nil
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	startTime := time.Now()
	logger.WithFields(logger.Fields{"pool_id": p.Address}).Info("started getting new pool state")
	defer func() {
		logger.WithFields(logger.Fields{
			"pool_id":     p.Address,
			"duration_ms": time.Since(startTime).Milliseconds(),
		}).Info("finished getting new pool state")
	}()

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}
	if staticExtra.PoolIdx == 0 {
		return p, fmt.Errorf("StaticExtra.PoolIdx is zero")
	}

	var extra Extra
	if len(p.Extra) != 0 {
		if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
			return p, err
		}
	}

	blockNumBI, err := t.fetchReserves(ctx, &p, &staticExtra)
	if err != nil {
		return p, err
	}
	blockNumber := blockNumBI.Uint64()

	open, err := t.swapPathOpen(ctx, blockNumBI)
	if err != nil {
		return p, err
	}
	if !open {
		// Swaps revert on-chain: report no liquidity, keep tracking so it recovers if reopened.
		p.Reserves = entity.PoolReserves{"0", "0"}
	}

	var state *TrackerExtra
	if extra.State == nil {
		state, err = t.stateTracker.LoadCentered(
			ctx,
			common.HexToAddress(staticExtra.Base),
			common.HexToAddress(staticExtra.Quote),
			staticExtra.PoolIdx, blockNumBI,
			t.cfg.TickRange,
		)
	} else {
		window := t.tickWindow(&extra.State.Curve)
		var changed bool
		state, changed, err = t.stateTracker.Refresh(ctx, extra.State, blockNumBI, window)
		if err == nil && !changed {
			state = extra.State
		}
	}
	if err != nil {
		return p, err
	}
	extra.State = state

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}
	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	p.BlockNumber = blockNumber

	return p, nil
}

// swapPathOpen reports whether CrocSwapDex.userCmd(SWAP_PROXY_IDX, ...), the only entry the
// executor uses, can run: governance can clear the swap sidecar or enter safe mode.
func (t *PoolTracker) swapPathOpen(ctx context.Context, blockNum *big.Int) (bool, error) {
	words, err := t.stateTracker.Fetcher.ReadSlotsBatch(ctx, []common.Hash{flagsSlot, swapProxySlot}, blockNum)
	if err != nil {
		return false, fmt.Errorf("read swap path slots: %w", err)
	}
	return isSwapPathOpen(words[0], words[1]), nil
}

// isSwapPathOpen mirrors ProxyCaller.assertProxy for callpath 1: proxyPaths_[1] must be set
// and inSafeMode_ must be off.
func isSwapPathOpen(flags, swapProxy *big.Int) bool {
	var b [32]byte
	flags.FillBytes(b[:])
	return swapProxy.Sign() != 0 && b[31-inSafeModeByte] == 0
}

// fetchReserves reads reserves at latest via Multicall's aggregate(), which returns the
// block it executed at for free — avoids a separate eth_blockNumber round trip just to pin
// the subsequent tick/curve reads to the same snapshot.
func (t *PoolTracker) fetchReserves(ctx context.Context, p *entity.Pool, sE *StaticExtra) (*big.Int, error) {
	reserves := make([]*big.Int, 2)
	swapDex := common.HexToAddress(t.cfg.SwapDex)

	req := t.ethrpcClient.R().SetContext(ctx)
	for i, addr := range [2]string{sE.Base, sE.Quote} {
		if valueobject.IsZero(addr) {
			req.AddCall(&ethrpc.Call{
				ABI:    abi.Multicall3ABI,
				Target: t.cfg.Multicall3,
				Method: abi.Multicall3GetEthBalance,
				Params: []any{swapDex},
			}, []any{&reserves[i]})
		} else {
			req.AddCall(&ethrpc.Call{
				ABI:    abi.Erc20ABI,
				Target: addr,
				Method: abi.Erc20BalanceOfMethod,
				Params: []any{swapDex},
			}, []any{&reserves[i]})
		}
	}
	resp, err := req.Aggregate()
	if err != nil {
		return nil, err
	}
	if resp.BlockNumber == nil {
		return nil, fmt.Errorf("aggregate returned no block number")
	}

	p.Reserves = bignum.ToStrings(reserves)
	return resp.BlockNumber, nil
}

func (t *PoolTracker) tickWindow(prevCurve *CurveState) TickWindow {
	if t.cfg.TickRange <= 0 {
		return FullTickWindow
	}
	if prevCurve == nil || prevCurve.PriceRoot.IsZero() {
		return FullTickWindow
	}

	center := GetTickAtSqrtRatio(prevCurve.PriceRoot)
	minTick := center - t.cfg.TickRange
	maxTick := center + t.cfg.TickRange
	if minTick < FullTickWindow.MinTick {
		minTick = FullTickWindow.MinTick
	}
	if maxTick > FullTickWindow.MaxTick {
		maxTick = FullTickWindow.MaxTick
	}

	return TickWindow{MinTick: minTick, MaxTick: maxTick}
}
