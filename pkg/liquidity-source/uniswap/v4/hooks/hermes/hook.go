package hermes

import (
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

// Hook quotes a Hermes sister pool as a plain v4 pool and budgets the gas of its captures.
//
// The hook returns no swap delta and no fee override: the swapper's own swap is the sister pool's
// plain concentrated-liquidity swap. A capture before the swap can move the sister price first
// (towards the launchpad pool's price), which the router's slippage tolerance covers, as it does
// for any pool whose price moves between quote and fill. What the router must account for is gas.
type Hook struct {
	*uniswapv4.BaseHook
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	return &Hook{BaseHook: &uniswapv4.BaseHook{Exchange: exchange}}
}, HookAddresses...)

func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	result, err := h.BaseHook.BeforeSwap(params)
	if err != nil {
		return nil, err
	}
	result.Gas = hookGas
	return result, nil
}
