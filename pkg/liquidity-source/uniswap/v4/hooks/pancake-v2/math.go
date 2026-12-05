package pancakev2

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	uPipsDenom    = uint256.NewInt(pipsDenominator)
	uPairFeeDenom = uint256.NewInt(pairFeeDenominator)
	maxUint112    = new(uint256.Int).SubUint64(new(uint256.Int).Lsh(uint256.NewInt(1), 112), 1)
)

func (h *Hook) validate() error {
	if h.Pair == (common.Address{}) ||
		h.PairFeeNumerator == 0 || h.PairFeeNumerator > pairFeeDenominator ||
		h.FeePips > maxAuthorFeePips {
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
	if rIn.Gt(maxUint112) || rOut.Gt(maxUint112) {
		return zero, swapState{}, ErrInvalidState
	}

	var maxIn uint256.Int
	maxIn.Sub(maxUint112, &rIn)
	if amountIn.Gt(&maxIn) {
		return zero, swapState{}, ErrInvalidAmount
	}

	// Mirrors UniswapV2FeeAggregator._order (exact-in):
	//   adjusted = amountIn * pairFeeNumerator  (< 2^126)
	//   gross    = adjusted * rOut / (rIn * 10000 + adjusted)  (num < 2^238 < 2^256)
	//   fee      = gross * feePips / 1_000_000
	var feeNum, adjusted, denom, gross uint256.Int
	feeNum.SetUint64(uint64(h.PairFeeNumerator))
	adjusted.Mul(&amountIn, &feeNum)
	denom.Mul(&rIn, uPairFeeDenom)
	denom.Add(&denom, &adjusted)
	gross.Mul(&adjusted, &rOut)
	gross.Div(&gross, &denom)
	if gross.IsZero() {
		return zero, swapState{}, ErrInvalidAmount
	}

	var authorFee, feePips, net uint256.Int
	if h.FeePips > 0 {
		feePips.SetUint64(uint64(h.FeePips))
		authorFee.Mul(&gross, &feePips)
		authorFee.Div(&authorFee, uPipsDenom)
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

	next := h.State
	next.Reserves[inIdx].Add(&rIn, &amountIn)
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
	if rIn.Gt(maxUint112) || rOut.Gt(maxUint112) {
		return zero, swapState{}, ErrInvalidState
	}

	// 1. Invert exact-in protocol fee:
	//    net = afterAuthor - ceil(afterAuthor * pf / PIPS) = floor(afterAuthor * (PIPS - pf) / PIPS) >= amountOut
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

	// 3. Invert constant-product:
	//    floor(amountIn * N * rOut / (rIn * D + amountIn * N)) >= gross
	//    <=> amountIn >= ceil(rIn * gross * D / ((rOut - gross) * N))
	var num, denom, feeNum, amountIn uint256.Int
	num.Mul(&rIn, &gross)
	num.Mul(&num, uPairFeeDenom)
	feeNum.SetUint64(uint64(h.PairFeeNumerator))
	denom.Sub(&rOut, &gross)
	denom.Mul(&denom, &feeNum)

	num.SubUint64(&num, 1)
	amountIn.Div(&num, &denom)
	amountIn.AddUint64(&amountIn, 1)

	var maxIn uint256.Int
	maxIn.Sub(maxUint112, &rIn)
	if amountIn.Gt(&maxIn) {
		return zero, swapState{}, ErrInsufficientLiquidity
	}

	outCheck, next, err := h.quoteExactIn(zeroForOne, amountIn)
	if err != nil || outCheck.Lt(&amountOut) {
		return zero, swapState{}, ErrInsufficientLiquidity
	}
	return amountIn, next, nil
}
