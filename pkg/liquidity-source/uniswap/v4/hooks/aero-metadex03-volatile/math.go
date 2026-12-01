package aerometadex03volatile

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	uPipsDenom    = uint256.NewInt(pipsDenominator)
	uPoolFeeDenom = uint256.NewInt(poolFeeDenominator)
)

func (h *Hook) validate() error {
	if h.Pool == (common.Address{}) ||
		h.FeePips > maxAuthorFeePips ||
		h.PoolFeeBps[0] >= poolFeeDenominator ||
		h.PoolFeeBps[1] >= poolFeeDenominator {
		return ErrInvalidState
	}
	return nil
}

func (h *Hook) quoteExactIn(zeroForOne bool, amountIn uint256.Int) (uint256.Int, swapState, error) {
	var zero uint256.Int
	if err := h.validate(); err != nil {
		return zero, swapState{}, err
	}

	inIdx, outIdx := 0, 1
	if !zeroForOne {
		inIdx, outIdx = 1, 0
	}

	rIn := h.State.Reserves[inIdx]
	rOut := h.State.Reserves[outIdx]
	if rIn.IsZero() || rOut.IsZero() || amountIn.IsZero() {
		return zero, swapState{}, ErrInvalidAmount
	}

	// Mirrors Pool.getAmountOutWithTotalFee + VolatilePool._getAmountOut:
	//   feeIn            = amountIn * poolFeeBps / 10_000
	//   amountInAfterFee = amountIn - feeIn
	//   gross            = amountInAfterFee * rOut / (rIn + amountInAfterFee)
	var feeBps, feeIn, amountInAfterFee, denom, gross uint256.Int
	if bps := h.PoolFeeBps[inIdx]; bps > 0 {
		feeBps.SetUint64(uint64(bps))
		big256.MulDivDown(&feeIn, &amountIn, &feeBps, uPoolFeeDenom)
	}
	amountInAfterFee.Sub(&amountIn, &feeIn)
	if amountInAfterFee.IsZero() {
		return zero, swapState{}, ErrInvalidAmount
	}

	if _, overflow := denom.AddOverflow(&rIn, &amountInAfterFee); overflow {
		return zero, swapState{}, ErrInvalidAmount
	}
	big256.MulDivDown(&gross, &amountInAfterFee, &rOut, &denom)
	if gross.IsZero() {
		return zero, swapState{}, ErrInvalidAmount
	}

	// Mirrors AeroMetaDEX03VolatileAggregator._order (exact-in):
	//   authorFee = gross * feePips / 1_000_000
	//   net       = gross - authorFee
	var authorFee, feePips, net uint256.Int
	if h.FeePips > 0 {
		feePips.SetUint64(uint64(h.FeePips))
		big256.MulDivDown(&authorFee, &gross, &feePips, uPipsDenom)
	}
	net.Sub(&gross, &authorFee)
	if net.IsZero() {
		return zero, swapState{}, ErrInvalidAmount
	}

	// Mirrors ProtocolFees._calculateProtocolFeeAmount (exact-in):
	//   protoFee = ceil(net * protocolFee / 1_000_000)
	if pf := h.ProtocolFee[inIdx]; pf > 0 {
		if pf >= pipsDenominator {
			return zero, swapState{}, ErrInvalidState
		}
		var uPF, protoFee uint256.Int
		uPF.SetUint64(uint64(pf))
		big256.MulDivUp(&protoFee, &net, &uPF, uPipsDenom)
		if !protoFee.Lt(&net) {
			return zero, swapState{}, ErrInvalidAmount
		}
		net.Sub(&net, &protoFee)
	}

	if net.BitLen() > 127 {
		return zero, swapState{}, ErrInvalidAmount
	}

	// In Pool.swap, feeIn is transferred to PoolFees, so reserveIn increases by amountInAfterFee.
	next := h.State
	next.Reserves[inIdx].Add(&rIn, &amountInAfterFee)
	next.Reserves[outIdx].Sub(&rOut, &gross)
	return net, next, nil
}

// quoteExactOut returns the minimal amountIn such that quoteExactIn(zeroForOne, amountIn) >= amountOut.
func (h *Hook) quoteExactOut(zeroForOne bool, amountOut uint256.Int) (uint256.Int, swapState, error) {
	var zero uint256.Int
	if err := h.validate(); err != nil {
		return zero, swapState{}, err
	}

	inIdx, outIdx := 0, 1
	if !zeroForOne {
		inIdx, outIdx = 1, 0
	}

	rIn := h.State.Reserves[inIdx]
	rOut := h.State.Reserves[outIdx]
	if rIn.IsZero() || rOut.IsZero() || amountOut.IsZero() {
		return zero, swapState{}, ErrInvalidAmount
	}

	// 1. Invert exact-in protocol fee:
	//    net = afterAuthor - ceil(afterAuthor * pf / PIPS) >= amountOut
	//    <=> afterAuthor >= ceil(amountOut * PIPS / (PIPS - pf))
	afterAuthor := amountOut
	if pf := h.ProtocolFee[inIdx]; pf > 0 {
		if pf >= pipsDenominator {
			return zero, swapState{}, ErrInvalidState
		}
		var keep uint256.Int
		keep.SetUint64(uint64(pipsDenominator - pf))
		big256.MulDivUp(&afterAuthor, &amountOut, uPipsDenom, &keep)
	}

	// 2. Invert exact-in author fee:
	//    afterAuthor = gross - floor(gross * feePips / PIPS) >= target
	//    <=> gross >= floor((target - 1) * PIPS / (PIPS - feePips)) + 1
	gross := afterAuthor
	if h.FeePips > 0 {
		var keep, tmp uint256.Int
		keep.SetUint64(uint64(pipsDenominator - h.FeePips))
		tmp.SubUint64(&afterAuthor, 1)
		big256.MulDivDown(&gross, &tmp, uPipsDenom, &keep)
		gross.AddUint64(&gross, 1)
	}

	if !gross.Lt(&rOut) {
		return zero, swapState{}, ErrInsufficientLiquidity
	}

	// 3. Invert VolatilePool._getAmountOut:
	//    amountInAfterFee = ceil(rIn * gross / (rOut - gross))
	var denomOut, amountInAfterFee uint256.Int
	denomOut.Sub(&rOut, &gross)
	big256.MulDivUp(&amountInAfterFee, &rIn, &gross, &denomOut)
	if amountInAfterFee.IsZero() {
		return zero, swapState{}, ErrInvalidAmount
	}

	// 4. Invert Pool.getAmountInWithTotalFee:
	//    amountIn = amountInAfterFee + floor(feeBps * (amountInAfterFee - 1) / (10_000 - feeBps))
	amountIn := amountInAfterFee
	if bps := h.PoolFeeBps[inIdx]; bps > 0 {
		var uBps, keep, tmp, feeAdd uint256.Int
		uBps.SetUint64(uint64(bps))
		keep.SetUint64(uint64(poolFeeDenominator - bps))
		tmp.SubUint64(&amountInAfterFee, 1)
		big256.MulDivDown(&feeAdd, &uBps, &tmp, &keep)
		if _, overflow := amountIn.AddOverflow(&amountInAfterFee, &feeAdd); overflow {
			return zero, swapState{}, ErrInsufficientLiquidity
		}
	}

	if amountIn.BitLen() > 127 {
		return zero, swapState{}, ErrInsufficientLiquidity
	}

	// Guard against 1-wei rounding shortfall in exact-out fee inversion.
	outCheck, next, err := h.quoteExactIn(zeroForOne, amountIn)
	if err != nil || outCheck.Lt(&amountOut) {
		amountIn.AddUint64(&amountIn, 1)
		if amountIn.BitLen() > 127 {
			return zero, swapState{}, ErrInsufficientLiquidity
		}
		outCheck, next, err = h.quoteExactIn(zeroForOne, amountIn)
		if err != nil || outCheck.Lt(&amountOut) {
			return zero, swapState{}, ErrInsufficientLiquidity
		}
	}
	return amountIn, next, nil
}
