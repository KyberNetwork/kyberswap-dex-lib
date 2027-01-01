package deli

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// slot0LpFee is the LP fee in the pool's slot0, which DeliHook reads as its own fee. Pool.SwapFee also
// holds the zeroForOne protocol fee, so with a protocol fee the LP fee is the high half of Extra pF.
func slot0LpFee(pool *entity.Pool) uint64 {
	var extra struct {
		Fees uint64 `json:"pF"`
	}
	if json.Unmarshal([]byte(pool.Extra), &extra) == nil && extra.Fees != 0 {
		return extra.Fees >> 24
	}
	return uint64(pool.SwapFee)
}

// Hook of idle takes 3% fee of ETH token
type Hook struct {
	*uniswapv4.BaseHook
	FeeTier      *uint256.Int
	isWBTLToken0 bool
	// gauges is replaced, never written in place: quotes and clones share it.
	gauges gauges
}

// swapInfo carries the gauges a quote leaves behind: BeforeSwap hands it out and AfterSwap fills it.
type swapInfo struct {
	gauges gauges
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	hook := &Hook{
		BaseHook: &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4Deli},
	}
	if pool := param.Pool; pool != nil {
		hook.FeeTier = uint256.NewInt(slot0LpFee(param.Pool))
		hook.isWBTLToken0 = param.Pool.Tokens[0].Address == wBLT
	}
	var extra hookExtra
	if param.HookExtra.Unmarshal(&extra) == nil {
		hook.gauges = extra.Gauges
	}
	return hook
}, HookAddresses...)

func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	deltaSpecified := new(uint256.Int)
	if !params.CalcOut {
		// With wBLT in, AfterSwap adds the fee to the input the pool takes.
		if params.ZeroForOne != h.isWBTLToken0 {
			return nil, ErrExactOut
		} else if h.FeeTier.Cmp(UFeeDenom) >= 0 {
			return nil, ErrInvalidFee
		}
	} else if params.ZeroForOne == h.isWBTLToken0 {
		big256.MulDivUp(deltaSpecified, params.AmountSpecified, h.FeeTier, UFeeDenom)
	}
	// The hook overrides the pool's LP fee to 0 and charges its own, so the pool adds only the protocol fee.
	result := &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   deltaSpecified,
		DeltaUnspecified: new(uint256.Int),
		SwapFee:          uniswapv4.OverrideFeeFlag,
	}
	if len(h.gauges) > 0 {
		result.SwapInfo = new(swapInfo)
	}
	return result, nil
}

func (h *Hook) AfterSwap(params *uniswapv4.AfterSwapParams) (*uniswapv4.AfterSwapResult, error) {
	if params.RemainingAmountIn != nil && !params.RemainingAmountIn.IsZero() {
		return nil, ErrPartialFill
	}
	if len(h.gauges) > 0 && params.SqrtPriceX96After != nil {
		next, err := h.gauges.poke(params.SqrtPriceX96After)
		if err != nil {
			return nil, err
		}
		if params.BeforeSwapResult != nil {
			if info, ok := params.BeforeSwapResult.SwapInfo.(*swapInfo); ok {
				info.gauges = next
			}
		}
	}
	hookFeeAmt := new(uint256.Int)
	if !params.CalcOut {
		// The fee of the smallest input that leaves AmountIn to the pool once its own fee, rounded up, is taken.
		big256.MulDivUp(hookFeeAmt, params.AmountIn, h.FeeTier, new(uint256.Int).Sub(UFeeDenom, h.FeeTier))
	} else if params.ZeroForOne != h.isWBTLToken0 {
		hookFeeAmt = h.wBLTFeeOnInput(params)
	}
	return &uniswapv4.AfterSwapResult{
		HookFee: hookFeeAmt,
	}, nil
}

// wBLTFeeOnInput is the wBLT fee DeliHook.beforeSwap computes for an exact-input swap that buys wBLT: the
// input amount's fee, rounded up, converted to wBLT at the pre-swap spot price (rounded up twice).
func (h *Hook) wBLTFeeOnInput(params *uniswapv4.AfterSwapParams) *uint256.Int {
	var fee, inter uint256.Int
	big256.MulDivUp(&fee, params.AmountSpecified, h.FeeTier, UFeeDenom)
	mul, div := params.SqrtPriceX96, Q96 // token0 in, so wBLT is token1: fee * price
	if !params.ZeroForOne {
		mul, div = Q96, params.SqrtPriceX96
	}
	big256.MulDivUp(&inter, &fee, mul, div)
	return big256.MulDivUp(&fee, &inter, mul, div)
}

func (h *Hook) CloneState() uniswapv4.Hook {
	return new(*h)
}

// UpdateBalance moves the gauges to where the applied swap's pokePool left them.
func (h *Hook) UpdateBalance(info any) {
	if swap, ok := info.(*swapInfo); ok && swap.gauges != nil {
		h.gauges = swap.gauges
	}
}
