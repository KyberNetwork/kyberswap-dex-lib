package pharaohv3

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
)

var uPips = uint256.NewInt(pipsDenominator)

func (h *Hook) buildV3Pool() (*uniswapv3.Pool, error) {
	if (h.Pool == common.Address{}) || h.Fee >= uint32(uniswapv3.FeeMax) ||
		h.FeePips > maxAuthorFeePips || h.TickSpacing <= 0 || len(h.Ticks) == 0 ||
		h.State.Liquidity.BitLen() > 128 ||
		h.State.Tick < uniswapv3.MinTick || h.State.Tick > uniswapv3.MaxTick ||
		h.State.SqrtPriceX96.Lt(uniswapv3.MinSqrtRatioU256) ||
		!h.State.SqrtPriceX96.Lt(uniswapv3.MaxSqrtRatioU256) {
		return nil, ErrInvalidState
	}
	if len(h.tickSqrtPrices) == len(h.Ticks) {
		return &uniswapv3.Pool{
			Fee:            uniswapv3.FeeAmount(h.Fee),
			TickSpacing:    h.TickSpacing,
			TickCurrent:    h.State.Tick,
			SqrtRatioX96:   h.State.SqrtPriceX96,
			Liquidity:      h.State.Liquidity,
			Ticks:          h.Ticks,
			TickSqrtPrices: h.tickSqrtPrices,
		}, nil
	}
	p, err := uniswapv3.NewPool(
		uniswapv3.FeeAmount(h.Fee),
		h.State.SqrtPriceX96,
		h.State.Liquidity,
		h.State.Tick,
		h.Ticks,
		h.TickSpacing,
	)
	if err != nil {
		return nil, ErrInvalidState
	}
	return p, nil
}

func sqrtPriceLimit(zeroForOne bool) uint256.Int {
	if zeroForOne {
		return *uniswapv3.MinSqrtRatioU256P1
	}
	return *uniswapv3.MaxSqrtRatioU256M1
}

// feeOnOutput mirrors PharaohV3Aggregator.feeOnOutput: floor(gross * feePips / 1e6).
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

// grossUp mirrors PharaohV3Aggregator.grossUp: smallest g with g - floor(g * feePips / 1e6) >= out.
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
