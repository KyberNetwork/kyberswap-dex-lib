package pool

// AsCalcAmtIn reports exact-out support even when AsIPoolSim wrapped a legacy pool.
// Pools without exact-out support must still use the caller's approximation.
func AsCalcAmtIn(sim IPoolSim) (ICalcAmtIn, bool) {
	raw := UnwrapPoolSim(sim)
	if native, ok := raw.(ICalcAmtIn); ok {
		return native, true
	}
	if legacy, ok := raw.(IPoolExactOutSimulator); ok {
		return legacyExactOut{legacy}, true
	}
	return nil, false
}

type legacyExactOut struct {
	IPoolExactOutSimulator
}

func (p legacyExactOut) CalcAmtIn(params CalcAmtInParams) (*CalcAmtInResult, error) {
	result, err := p.CalcAmountIn(CalcAmountInParams{
		TokenAmountOut: tokenAmountFromAmt(&params.TokenAmountOut),
		TokenIn:        params.TokenIn,
		Limit:          AsSwapLimitBig(params.Limit),
	})
	if err != nil || result == nil {
		return nil, err
	}
	in, err := tokenAmountPtrToAmt(result.TokenAmountIn)
	if err != nil {
		return nil, err
	}
	remaining, err := tokenAmountPtrToAmt(result.RemainingTokenAmountOut)
	if err != nil {
		return nil, err
	}
	return &CalcAmtInResult{
		TokenAmountIn:           in,
		RemainingTokenAmountOut: remaining,
		Gas:                     result.Gas,
		SwapInfo:                result.SwapInfo,
	}, nil
}
