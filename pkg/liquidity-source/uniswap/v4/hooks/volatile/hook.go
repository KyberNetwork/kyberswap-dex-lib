package volatile

import (
	"context"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

// Extra is the hook's tracked state, read at one block together with the pool's slot0.
type Extra struct {
	Config FeeConfig `json:"c"`
	State  FeeState  `json:"s"`
}

type Hook struct {
	uniswapv4.Hook `json:"-"`
	Extra
	// advanced: State already holds this block's top-of-block advance (a swap of this sim ran).
	advanced bool
}

// SwapInfo carries the advanced fee state a first swap leaves behind, like the hook's on-chain write.
type SwapInfo struct {
	State FeeState
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	h := &Hook{Hook: &uniswapv4.BaseHook{Exchange: DexType}}
	_ = param.HookExtra.Unmarshal(&h.Extra)
	return h
}, HookAddress, HookAddressRobinhood)

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	poolID := common.HexToHash(param.Pool.Address)
	target := hexutil.Encode(param.HookAddress[:])
	// ethrpc needs one struct target (abi tags) for a multi-output call; uintN decodes into uint256.Int.
	var state struct {
		BlockNumber  *uint256.Int `abi:"blockNumber"` // unused: a sim swap always runs in a later block
		SqrtPriceTop *uint256.Int `abi:"sqrtPriceTopX96"`
		AskPermFee   *uint256.Int `abi:"askPermFeeE6"`
		TempFee      *uint256.Int `abi:"tempFeeE6"`
		TempOnBid    bool         `abi:"tempOnBid"`
	}
	var cfg struct {
		RestingSpread          *uint256.Int `abi:"restingSpreadE6"`
		BackrunCaptureFraction *uint256.Int `abi:"backrunCaptureFractionE6"`
		MidFadeRate            *uint256.Int `abi:"midFadeRateE6"`
		MaxMidFade             *uint256.Int `abi:"maxMidFadeE6"`
		SkewRate               *uint256.Int `abi:"skewRateE6"`
		MaxSkewStep            *uint256.Int `abi:"maxSkewStepE6"`
		MaxSkew                *uint256.Int `abi:"maxSkewE6"`
		BackrunThreshold       *uint256.Int `abi:"backrunThresholdE6"`
		RestoreFraction        *uint256.Int `abi:"restoreFractionE6"`
		RestoreThreshold       *uint256.Int `abi:"restoreThresholdE6"`
	}
	if _, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
		SetOverrides(param.Overrides).
		AddCall(&ethrpc.Call{ABI: volatilePairHookABI, Target: target, Method: "feeState",
			Params: []any{poolID}}, []any{&state}).
		AddCall(&ethrpc.Call{ABI: volatilePairHookABI, Target: target, Method: "feeConfig",
			Params: []any{poolID}}, []any{&cfg}).
		Aggregate(); err != nil {
		return nil, err
	}

	c := FeeConfig{
		RestingSpread: uint32(cfg.RestingSpread.Uint64()), BackrunCaptureFraction: uint32(cfg.BackrunCaptureFraction.Uint64()),
		MidFadeRate: uint32(cfg.MidFadeRate.Uint64()), MaxMidFade: uint32(cfg.MaxMidFade.Uint64()),
		SkewRate: uint32(cfg.SkewRate.Uint64()), MaxSkewStep: uint32(cfg.MaxSkewStep.Uint64()),
		MaxSkew: uint32(cfg.MaxSkew.Uint64()), BackrunThreshold: uint32(cfg.BackrunThreshold.Uint64()),
		RestoreFraction: uint32(cfg.RestoreFraction.Uint64()), RestoreThreshold: uint32(cfg.RestoreThreshold.Uint64()),
	}
	s := FeeState{AskPermFee: uint32(state.AskPermFee.Uint64()), TempFee: uint32(state.TempFee.Uint64()), TempOnBid: state.TempOnBid}
	s.SqrtPriceTop = *state.SqrtPriceTop
	// The contract reverts getFee on an unset config; askPermFee <= restingSpread guards the unsigned subtractions.
	if c.RestingSpread == 0 || s.AskPermFee > c.RestingSpread {
		return nil, ErrInvalidFeeState
	}

	h.Extra = Extra{Config: c, State: s}
	return json.Marshal(h)
}

// BeforeSwap mirrors VolatilePairHook._beforeSwap. A sim swap runs in a later block than the tracked state,
// so the first one advances the state as the first swap of a new block does; later legs of the route
// (advanced) see that state and the post-swap price. The fee never depends on the swap size.
// The Robinhood impl zeroes the temp fee when the swap block exceeds the stored block by more than
// maxTempFeeBlockGap (2). Not modelled on purpose: the pool can't be assumed idle for over 2 blocks (~200ms), so the temp fee always applies.
func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if h.Config.RestingSpread == 0 {
		return nil, ErrPoolIsNotTracked
	}
	cur := params.SqrtPriceX96
	if cur == nil || cur.IsZero() {
		return nil, ErrInvalidSqrtPrice
	}

	res := &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   new(uint256.Int),
		DeltaUnspecified: new(uint256.Int),
		Gas:              HookGas,
	}
	state := h.State
	if !h.advanced {
		h.Config.advance(&state, cur)
		res.SwapInfo = &SwapInfo{State: state}
	}
	res.SwapFee = uniswapv4.FeeAmount(h.Config.fee(&state, cur, params.ZeroForOne))
	return res, nil
}

func (h *Hook) UpdateBalance(swapInfo any) {
	if info, ok := swapInfo.(*SwapInfo); ok && info != nil {
		h.State = info.State
		h.advanced = true
	}
}

// CloneState deep-copies: every field is a value, so a struct copy is enough.
func (h *Hook) CloneState() uniswapv4.Hook {
	cloned := *h
	return &cloned
}
