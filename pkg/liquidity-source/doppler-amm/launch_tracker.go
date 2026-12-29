package doppleramm

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	v3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
)

const maxLaunchLevels = 64

// feeProbeIn is small enough not to move the price and large enough to show the fee to the pip.
var feeProbeIn = uint256.NewInt(1_000_000_000_000)

type launchMarketState struct {
	SwapFeePips  *uint256.Int `abi:"swapFeePips"`
	SqrtPriceX96 *uint256.Int `abi:"sqrtPriceX96"`
	Level        *int256.Int  `abi:"level"`
	Unused3      *uint256.Int `abi:"unused3"`
	Unused4      *uint256.Int `abi:"unused4"`
	Liquidity    *uint256.Int `abi:"liquidity"`
}

type launchLevelInfo struct {
	Initialized  bool        `abi:"initialized"`
	LiquidityNet *int256.Int `abi:"liquidityNet"`
}

type launchLevelBounds struct {
	Spacing  *uint256.Int `abi:"spacing"`
	Count    *uint256.Int `abi:"count"`
	MinLevel *int256.Int  `abi:"minLevel"`
	MaxLevel *int256.Int  `abi:"maxLevel"`
}

// fetchLevels lists the initialized levels of a launch market, ascending. They
// are fixed at creation, so this runs once per market.
func (t *PoolTracker) fetchLevels(ctx context.Context, module string, marketID *uint256.Int) ([]int32, error) {
	var bounds launchLevelBounds
	if _, err := t.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: launchABI, Target: module, Method: "levelBounds", Params: []any{marketID}}, []any{&bounds}).
		Call(); err != nil {
		return nil, err
	}
	if bounds.Count == nil || !bounds.Count.IsUint64() || bounds.Count.Uint64() < 2 || bounds.Count.Uint64() > maxLaunchLevels ||
		bounds.MinLevel == nil || !bounds.MinLevel.IsInt64() {
		return nil, ErrUnsupportedMarket
	}
	count, level := int(bounds.Count.Uint64()), bounds.MinLevel.Int64()
	levels := make([]int32, 0, count)
	for len(levels) < count {
		var next *int256.Int
		if _, err := t.ethrpcClient.NewRequest().SetContext(ctx).
			AddCall(&ethrpc.Call{ABI: launchABI, Target: module, Method: "nextInitializedLevel",
				Params: []any{marketID, level}}, []any{&next}).
			Call(); err != nil {
			return nil, err
		}
		if next == nil || !next.IsInt64() || next.Int64() < level || next.Int64() > v3.MaxTick {
			return nil, ErrUnsupportedMarket
		}
		levels = append(levels, int32(next.Int64()))
		level = next.Int64() + 1
	}
	return levels, nil
}

func (t *PoolTracker) getLaunchState(
	ctx context.Context, p entity.Pool, static StaticExtra, marketID *uint256.Int,
) (entity.Pool, error) {
	if len(static.Levels) == 0 {
		levels, err := t.fetchLevels(ctx, static.Module, marketID)
		if err != nil {
			return p, err
		}
		static.Levels = levels
		staticBytes, err := json.Marshal(static)
		if err != nil {
			return p, err
		}
		p.StaticExtra = string(staticBytes)
	}

	var reserves marketReserves
	var fee protocolFee
	var state launchMarketState
	infos := make([]launchLevelInfo, len(static.Levels))
	req := t.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: ammABI, Target: static.AMM, Method: "reserves", Params: []any{marketID}}, []any{&reserves}).
		AddCall(&ethrpc.Call{ABI: ammABI, Target: static.AMM, Method: "protocolFeeForMarket", Params: []any{marketID}}, []any{&fee}).
		AddCall(&ethrpc.Call{ABI: launchABI, Target: static.Module, Method: "marketStates", Params: []any{marketID}}, []any{&state})
	for i, level := range static.Levels {
		req.AddCall(&ethrpc.Call{ABI: launchABI, Target: static.Module, Method: "levelInfo",
			Params: []any{marketID, level}}, []any{&infos[i]})
	}
	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	for _, ok := range resp.Result {
		if !ok {
			return p, ErrCallReverted
		}
	}
	if reserves.ReserveX == nil || reserves.ReserveY == nil || state.SqrtPriceX96 == nil || state.Liquidity == nil ||
		state.SwapFeePips == nil || !state.SwapFeePips.IsUint64() || state.SwapFeePips.Uint64() >= feePipsDenominator {
		return p, ErrCallReverted
	}
	if reserves.ReserveX.IsZero() && reserves.ReserveY.IsZero() {
		return p, ErrInsufficientLiquidity
	}

	extra := Extra{
		TokenX:      static.TokenX,
		BaseFeeBps:  fee.SwapBaseFeeBps,
		SwapFeePips: uint32(state.SwapFeePips.Uint64()),
	}
	extra.SqrtPriceX96, extra.Liquidity = state.SqrtPriceX96, state.Liquidity
	extra.Nets = make([]*int256.Int, len(infos))
	for i, info := range infos {
		if info.LiquidityNet == nil {
			return p, ErrCallReverted
		}
		extra.Nets[i] = info.LiquidityNet
	}
	if err := checkLaunchLiquidity(static.Levels, &extra); err != nil {
		return p, err
	}
	if extra.SwapFeePips == 0 {
		if extra.SwapFeePips, err = t.firstSwapFee(ctx, static, marketID, extra, resp.BlockNumber); err != nil {
			return p, err
		}
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}
	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{reserves.ReserveX.Dec(), reserves.ReserveY.Dec()}
	if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}
	p.Timestamp = time.Now().Unix()
	return p, nil
}

// firstSwapFee finds the fee of a market that stores none: the module sets it during the first swap, so only the
// quoter shows it before then. The fee is accepted only when it reproduces the quote to the wei.
func (t *PoolTracker) firstSwapFee(
	ctx context.Context, static StaticExtra, marketID *uint256.Int, extra Extra, block *big.Int,
) (uint32, error) {
	var quote struct{ ActualInputAmount, ActualOutputAmount *uint256.Int }
	if _, err := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block).
		AddCall(&ethrpc.Call{ABI: quoterABI, Target: static.Quoter, Method: "quoteSwapExactInput",
			Params: []any{marketID, false, feeProbeIn, []byte{}, []byte{}}}, []any{&quote}).
		Call(); err != nil {
		return 0, err
	}
	return solveLaunchFee(static, extra, quote.ActualOutputAmount)
}

// solveLaunchFee returns the fee with which a tokenY input of feeProbeIn gives quoted.
func solveLaunchFee(static StaticExtra, extra Extra, quoted *uint256.Int) (uint32, error) {
	s := PoolSimulator{extra: extra, staticExtra: static}
	if quoted == nil {
		return 0, ErrLaunchState
	}
	if err := s.initLaunch(); err != nil {
		return 0, err
	}
	noFee, _, err := s.launchOut(feeProbeIn, false)
	if err != nil {
		return 0, err
	}
	if noFee.IsZero() || quoted.Gt(&noFee) {
		return 0, ErrLaunchState
	}
	// The probe barely moves the price, so the output is proportional to the input: round to the nearest pip.
	var kept uint256.Int
	kept.MulDivOverflow(quoted, uint256.NewInt(2*feePipsDenominator), &noFee)
	kept.Rsh(kept.AddUint64(&kept, 1), 1)
	if kept.IsZero() {
		return 0, ErrLaunchState
	}
	s.extra.SwapFeePips = uint32(feePipsDenominator - kept.Uint64())
	if out, _, err := s.launchOut(feeProbeIn, false); err != nil || !out.Eq(quoted) {
		return 0, ErrLaunchState
	}
	return s.extra.SwapFeePips, nil
}

// checkLaunchLiquidity rejects state this source cannot model: the level nets
// must sum to zero, and the liquidity at the current price must equal the sum of
// the nets at or below it. A position the level list misses (for example fee
// compounding into full-range liquidity) breaks one of these.
func checkLaunchLiquidity(levels []int32, extra *Extra) error {
	var sum, atPrice, bound uint256.Int
	for i, level := range levels {
		if err := v3.GetSqrtRatioAtTick(int(level), &bound); err != nil {
			return err
		}
		sum.Add(&sum, (*uint256.Int)(extra.Nets[i]))
		if !bound.Gt(extra.SqrtPriceX96) {
			atPrice.Set(&sum)
		}
	}
	if !sum.IsZero() || !atPrice.Eq(extra.Liquidity) {
		return ErrLaunchState
	}
	return nil
}
