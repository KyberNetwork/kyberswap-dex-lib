package pancakev3bsc1bp

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
)

var uPips = uint256.NewInt(pipsDenominator)

func validateTicks(ticks []uniswapv3.TickU256, tickSpacing int) ([]uint256.Int, error) {
	if tickSpacing <= 0 || len(ticks) == 0 {
		return nil, ErrInvalidState
	}
	prices := make([]uint256.Int, len(ticks))
	for i, t := range ticks {
		if t.Index < uniswapv3.MinTick || t.Index > uniswapv3.MaxTick || t.Index%tickSpacing != 0 {
			return nil, ErrInvalidState
		}
		if i > 0 && t.Index <= ticks[i-1].Index {
			return nil, ErrInvalidState
		}
		if t.LiquidityGross == nil || t.LiquidityGross.IsZero() || t.LiquidityGross.BitLen() > 128 || t.LiquidityNet == nil {
			return nil, ErrInvalidState
		}
		if err := uniswapv3.GetSqrtRatioAtTick(t.Index, &prices[i]); err != nil {
			return nil, ErrInvalidState
		}
	}
	return prices, nil
}

func validateSqrtPriceForTick(tick int, sqrtPriceX96 uint256.Int) error {
	if tick < uniswapv3.MinTick || tick > uniswapv3.MaxTick ||
		sqrtPriceX96.Lt(uniswapv3.MinSqrtRatioU256) ||
		!sqrtPriceX96.Lt(uniswapv3.MaxSqrtRatioU256) {
		return ErrInvalidState
	}
	var lo, hi uint256.Int
	if err := uniswapv3.GetSqrtRatioAtTick(tick, &lo); err != nil || sqrtPriceX96.Lt(&lo) {
		return ErrInvalidState
	}
	// A zero-for-one swap finishing exactly on tick boundary k records tick = k-1 and
	// sqrtPriceX96 = getSqrtRatioAtTick(k), so allow sqrtPriceX96 <= getSqrtRatioAtTick(tick+1).
	if tick < uniswapv3.MaxTick {
		if err := uniswapv3.GetSqrtRatioAtTick(tick+1, &hi); err != nil || sqrtPriceX96.Gt(&hi) {
			return ErrInvalidState
		}
	}
	return nil
}

func (h *Hook) buildV3Pool() (*uniswapv3.Pool, error) {
	if (h.Pool == common.Address{}) || h.Fee >= uint32(uniswapv3.FeeMax) ||
		h.FeePips > maxAuthorFeePips || h.TickSpacing <= 0 || len(h.Ticks) == 0 ||
		h.State.Liquidity.BitLen() > 128 {
		return nil, ErrInvalidState
	}
	if err := validateSqrtPriceForTick(h.State.Tick, h.State.SqrtPriceX96); err != nil {
		return nil, err
	}
	tickSqrtPrices := h.tickSqrtPrices
	if len(tickSqrtPrices) != len(h.Ticks) {
		var err error
		tickSqrtPrices, err = validateTicks(h.Ticks, h.TickSpacing)
		if err != nil {
			return nil, err
		}
	}
	return &uniswapv3.Pool{
		Fee:            uniswapv3.FeeAmount(h.Fee),
		TickSpacing:    h.TickSpacing,
		TickCurrent:    h.State.Tick,
		SqrtRatioX96:   h.State.SqrtPriceX96,
		Liquidity:      h.State.Liquidity,
		Ticks:          h.Ticks,
		TickSqrtPrices: tickSqrtPrices,
	}, nil
}

func sqrtPriceLimit(zeroForOne bool) uint256.Int {
	if zeroForOne {
		return *uniswapv3.MinSqrtRatioU256P1
	}
	return *uniswapv3.MaxSqrtRatioU256M1
}

// feeOnOutput mirrors the hook's feeOnOutput: floor(gross * feePips / 1e6).
// Callers bound gross <= 2^127-1 and feePips <= 500, so gross*feePips fits in 136 bits.
func feeOnOutput(feePips uint32, gross uint256.Int) uint256.Int {
	var fee uint256.Int
	if feePips == 0 || gross.IsZero() {
		return fee
	}
	var fp uint256.Int
	fp.SetUint64(uint64(feePips))
	fee.Mul(&gross, &fp)
	fee.Div(&fee, uPips)
	return fee
}

// grossUp mirrors the hook's grossUp: smallest g with g - floor(g * feePips / 1e6) >= out.
// Callers bound out <= 2^127-1 and feePips <= 500, so g*feePips fits well within 256 bits.
func grossUp(feePips uint32, out uint256.Int) (uint256.Int, bool) {
	if feePips >= pipsDenominator {
		return uint256.Int{}, false
	}
	if feePips == 0 || out.IsZero() {
		return out, true
	}
	var denom, g, fp, prev, fee, net uint256.Int
	denom.SetUint64(uint64(pipsDenominator - feePips))
	fp.SetUint64(uint64(feePips))

	// g = (out * PIPS + denom - 1) / denom
	if err := uniswapv3.MulDivRoundingUpV2(&out, uPips, &denom, &g); err != nil {
		return uint256.Int{}, false
	}
	for !g.IsZero() {
		prev.SubUint64(&g, 1)
		fee.Mul(&prev, &fp)
		fee.Div(&fee, uPips)
		net.Sub(&prev, &fee)
		if net.Lt(&out) {
			break
		}
		g = prev
	}
	return g, true
}

func (h *Hook) quoteExactIn(zeroForOne bool, amountIn uint256.Int) (uint256.Int, swapState, int, int, error) {
	var zero uint256.Int
	v3Pool, err := h.buildV3Pool()
	if err != nil {
		return zero, swapState{}, 0, 0, err
	}

	inIdx, outIdx := 0, 1
	if !zeroForOne {
		inIdx, outIdx = 1, 0
	}

	sr, err := v3Pool.GetOutputAmountV2(zeroForOne, amountIn, sqrtPriceLimit(zeroForOne))
	if err != nil || !sr.RemainingAmountIn.IsZero() || sr.Liquidity.BitLen() > 128 {
		return zero, swapState{}, 0, 0, ErrInsufficientLiquidity
	}
	gross := sr.AmountCalculated
	if gross.IsZero() || gross.BitLen() > 127 || gross.Gt(&h.State.Reserves[outIdx]) {
		return zero, swapState{}, 0, 0, ErrInsufficientLiquidity
	}

	var nextReserveIn uint256.Int
	if _, overflow := nextReserveIn.AddOverflow(&h.State.Reserves[inIdx], &amountIn); overflow {
		return zero, swapState{}, 0, 0, ErrInvalidAmount
	}

	authorFee := feeOnOutput(h.FeePips, gross)
	var netOut uint256.Int
	netOut.Sub(&gross, &authorFee)

	if pf := h.ProtocolFee[inIdx]; pf != 0 {
		if pf >= pipsDenominator {
			return zero, swapState{}, 0, 0, ErrInvalidState
		}
		var pfFee, uPF uint256.Int
		uPF.SetUint64(uint64(pf))
		if err := uniswapv3.MulDivRoundingUpV2(&netOut, &uPF, uPips, &pfFee); err != nil {
			return zero, swapState{}, 0, 0, ErrInvalidState
		}
		if !pfFee.Lt(&netOut) {
			return zero, swapState{}, 0, 0, ErrInsufficientLiquidity
		}
		netOut.Sub(&netOut, &pfFee)
	}
	if netOut.IsZero() {
		return zero, swapState{}, 0, 0, ErrInsufficientLiquidity
	}

	next := swapState{
		SqrtPriceX96: sr.SqrtRatioX96,
		Liquidity:    sr.Liquidity,
		Tick:         sr.CurrentTick,
		Reserves:     h.State.Reserves,
	}
	next.Reserves[inIdx] = nextReserveIn
	next.Reserves[outIdx].Sub(&next.Reserves[outIdx], &gross)
	return netOut, next, sr.CrossInitTickLoops, sr.CrossEmptyWordLoops, nil
}

func (h *Hook) quoteExactOut(zeroForOne bool, amountOut uint256.Int) (uint256.Int, swapState, int, int, error) {
	var zero uint256.Int
	v3Pool, err := h.buildV3Pool()
	if err != nil {
		return zero, swapState{}, 0, 0, err
	}

	inIdx, outIdx := 0, 1
	if !zeroForOne {
		inIdx, outIdx = 1, 0
	}

	grossWanted, ok := grossUp(h.FeePips, amountOut)
	if !ok || grossWanted.IsZero() || grossWanted.BitLen() > 127 || grossWanted.Gt(&h.State.Reserves[outIdx]) {
		return zero, swapState{}, 0, 0, ErrInsufficientLiquidity
	}

	sr, err := v3Pool.GetInputAmountV2(zeroForOne, grossWanted, sqrtPriceLimit(zeroForOne))
	if err != nil || !sr.RemainingAmountIn.IsZero() || sr.Liquidity.BitLen() > 128 {
		return zero, swapState{}, 0, 0, ErrInsufficientLiquidity
	}
	rawIn := sr.AmountCalculated
	if rawIn.IsZero() {
		return zero, swapState{}, 0, 0, ErrInsufficientLiquidity
	}

	totalIn := rawIn
	if pf := h.ProtocolFee[inIdx]; pf != 0 {
		if pf >= pipsDenominator {
			return zero, swapState{}, 0, 0, ErrInvalidState
		}
		var pfFee, uPF, denom uint256.Int
		uPF.SetUint64(uint64(pf))
		denom.SetUint64(uint64(pipsDenominator - pf))
		if err := uniswapv3.MulDivRoundingUpV2(&rawIn, &uPF, &denom, &pfFee); err != nil {
			return zero, swapState{}, 0, 0, ErrInvalidState
		}
		if _, overflow := totalIn.AddOverflow(&rawIn, &pfFee); overflow {
			return zero, swapState{}, 0, 0, ErrInsufficientLiquidity
		}
	}
	if totalIn.BitLen() > 127 {
		return zero, swapState{}, 0, 0, ErrInsufficientLiquidity
	}

	var nextReserveIn uint256.Int
	if _, overflow := nextReserveIn.AddOverflow(&h.State.Reserves[inIdx], &rawIn); overflow {
		return zero, swapState{}, 0, 0, ErrInvalidAmount
	}

	next := swapState{
		SqrtPriceX96: sr.SqrtRatioX96,
		Liquidity:    sr.Liquidity,
		Tick:         sr.CurrentTick,
		Reserves:     h.State.Reserves,
	}
	next.Reserves[inIdx] = nextReserveIn
	next.Reserves[outIdx].Sub(&next.Reserves[outIdx], &grossWanted)
	return totalIn, next, sr.CrossInitTickLoops, sr.CrossEmptyWordLoops, nil
}
