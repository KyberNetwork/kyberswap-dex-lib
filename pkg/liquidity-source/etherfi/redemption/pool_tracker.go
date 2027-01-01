package redemption

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

type redemptionInfo struct {
	Limit struct {
		Capacity   uint64
		Remaining  uint64
		LastRefill uint64
		RefillRate uint64
	}
	ExitFeeSplitToTreasuryInBps uint16
	ExitFeeInBps                uint16
	LowWatermarkInBpsOfTvl      uint16
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{config: cfg, ethrpcClient: ethrpcClient}, nil
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params.Overrides)
}

// getNewPoolState reads the manager, then everything it names, at one block.
func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	if len(p.Tokens) != 4 {
		return p, ErrInvalidPool
	}
	manager, eeth, weeth, steth := p.Address, p.Tokens[idxEETH].Address, p.Tokens[idxWeETH].Address,
		p.Tokens[idxStETH].Address

	var (
		liquidityPool, restaker, priceFeed, rateLimiter common.Address
		paused                                          bool
		pausedUntil, staleWindow, maxThreshold          *big.Int
		infos                                           [2]redemptionInfo
	)
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides)
	call := func(target string, method string, out any, params ...any) {
		abi := depsABI
		if target == manager {
			abi = managerABI
		}
		req.AddCall(&ethrpc.Call{ABI: abi, Target: target, Method: method, Params: params}, []any{out})
	}
	call(manager, "liquidityPool", &liquidityPool)
	call(manager, "etherFiRestaker", &restaker)
	call(manager, "stEthPriceFeed", &priceFeed)
	call(manager, "paused", &paused)
	call(manager, "pausedUntil", &pausedUntil)
	call(manager, "stalePriceWindow", &staleWindow)
	call(manager, "maxPriceThreshold", &maxThreshold)
	call(manager, "tokenToRedemptionInfo", &infos[outETH], common.HexToAddress(valueobject.NativeAddress))
	call(manager, "tokenToRedemptionInfo", &infos[outStETH], common.HexToAddress(steth))
	call(eeth, "rateLimiter", &rateLimiter)
	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	// ethrpc returns no error and no block when the result count differs from the call count
	if resp.BlockNumber == nil {
		return p, ErrNoBlockNumber
	}
	if err := allSucceeded(resp); err != nil {
		return p, err
	}
	block := resp.BlockNumber

	var (
		pooled, inLp, shares, lidoTotal, lidoExternal, lidoShares, lidoExternalShares, rsShares *big.Int
		lpUntil, eethUntil, weethUntil, rsUntil                                                 *big.Int
		lpPaused, eethPaused, weethPaused, rsPaused, lidoStopped                                bool
		burnLimit                                                                               uint64
		round                                                                                   struct {
			RoundId         *big.Int
			Answer          *big.Int
			StartedAt       *big.Int
			UpdatedAt       *big.Int
			AnsweredInRound *big.Int
		}
	)
	req = t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).SetBlockNumber(block)
	lp, rs := liquidityPool.String(), restaker.String()
	call(lp, "getTotalPooledEther", &pooled)
	call(lp, "totalValueInLp", &inLp)
	call(lp, "paused", &lpPaused)
	call(lp, "pausedUntil", &lpUntil)
	call(eeth, "totalShares", &shares)
	call(eeth, "paused", &eethPaused)
	call(eeth, "pausedUntil", &eethUntil)
	call(weeth, "paused", &weethPaused)
	call(weeth, "pausedUntil", &weethUntil)
	call(rs, "paused", &rsPaused)
	call(rs, "pausedUntil", &rsUntil)
	call(steth, "isStopped", &lidoStopped)
	call(steth, "getTotalPooledEther", &lidoTotal)
	call(steth, "getExternalEther", &lidoExternal)
	call(steth, "getTotalShares", &lidoShares)
	call(steth, "getExternalShares", &lidoExternalShares)
	call(steth, "sharesOf", &rsShares, restaker)
	call(rateLimiter.String(), "consumable", &burnLimit, [32]byte(eETHBurnLimitID))
	req.AddCall(&ethrpc.Call{ABI: depsABI, Target: priceFeed.String(), Method: "latestRoundData"}, []any{&round})
	if resp, err = req.TryAggregate(); err != nil {
		return p, err
	}
	if err := allSucceeded(resp); err != nil {
		return p, err
	}
	now, err := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block).GetCurrentBlockTimestamp()
	if err != nil {
		return p, err
	}

	extra := Extra{
		BurnLimit:     burnLimit,
		Paused:        paused || eethPaused,
		PausedUntil:   max(pausedUntil.Uint64(), eethUntil.Uint64()),
		LPPaused:      lpPaused,
		LPPausedUntil: lpUntil.Uint64(),
		StETHPaused:   rsPaused || lidoStopped,
		StETHUntil:    rsUntil.Uint64(),
		WeETHPaused:   weethPaused,
		WeETHUntil:    weethUntil.Uint64(),

		PriceUpdatedAt:   round.UpdatedAt.Uint64(),
		StalePriceWindow: staleWindow.Uint64(),
	}
	extra.TotalPooledEther.SetFromBig(pooled)
	extra.TotalValueInLp.SetFromBig(inLp)
	extra.TotalShares.SetFromBig(shares)
	var external uint256.Int
	extra.StETHInternalEther.SetFromBig(lidoTotal)
	external.SetFromBig(lidoExternal)
	extra.StETHInternalEther.Sub(&extra.StETHInternalEther, &external)
	extra.StETHInternalShares.SetFromBig(lidoShares)
	external.SetFromBig(lidoExternalShares)
	extra.StETHInternalShares.Sub(&extra.StETHInternalShares, &external)
	extra.RestakerStETHShares.SetFromBig(rsShares)
	extra.MaxPriceThreshold.SetFromBig(maxThreshold)
	if round.Answer.Sign() > 0 {
		extra.PriceAnswer.SetFromBig(round.Answer)
	}
	for i, info := range infos {
		limit := info.Limit
		// BucketLimiter._refill: (2^64)^2 fits 256 bits
		var bucket, rate uint256.Int
		bucket.Mul(bucket.SetUint64(now-min(now, limit.LastRefill)), rate.SetUint64(limit.RefillRate))
		bucket.AddUint64(&bucket, limit.Remaining)
		extra.Outputs[i] = Output{
			Bucket:       limit.Capacity,
			FeeBps:       uint64(info.ExitFeeInBps),
			SplitBps:     uint64(info.ExitFeeSplitToTreasuryInBps),
			WatermarkBps: uint64(info.LowWatermarkInBpsOfTvl),
		}
		if bucket.IsUint64() {
			extra.Outputs[i].Bucket = min(limit.Capacity, bucket.Uint64())
		}
	}
	if extra.TotalPooledEther.IsZero() || extra.TotalShares.IsZero() || extra.StETHInternalShares.IsZero() ||
		extra.StETHInternalEther.IsZero() {
		return p, fmt.Errorf("%w: empty totals", ErrInvalidPool)
	}

	// by pointer: uint256.Int only marshals as a number when addressable
	extraBytes, err := json.Marshal(&extra)
	if err != nil {
		return p, err
	}
	sim := PoolSimulator{Extra: extra}
	p.Reserves = make(entity.PoolReserves, 0, len(p.Tokens))
	for _, reserve := range sim.GetReserves() {
		p.Reserves = append(p.Reserves, reserve.Dec())
	}
	p.Extra = string(extraBytes)
	p.BlockNumber = block.Uint64()
	p.Timestamp = time.Now().Unix()
	return p, nil
}

func allSucceeded(resp *ethrpc.Response) error {
	for i, ok := range resp.Result {
		if !ok {
			return fmt.Errorf("etherfi-redemption: state read %d reverted", i)
		}
	}
	return nil
}
