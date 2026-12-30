package liquidityshield

import (
	"context"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Hook implements KyberSwap's Uniswap v4 hook interface for LiquidityShieldV4Hook (0x00C4).
//
// On-chain behavior:
//   - Empty/invalid hookData triggers a non-reverting calm fallback in beforeSwap
//     returning defaultPoolFeeBps (500 pips = 5 bps on Mainnet) with zero afterSwap delta.
//   - Signed 384-byte EIP-712 hookData overrides the fee within [minFeePips, maxFeePips]
//     (1 bps - 100 bps) and accrues protocolFeeShareBps in afterSwap via ERC-6909.
type Hook struct {
	uniswapv4.Hook
	Extra
}

// Extra stores tracked on-chain fee parameters for LiquidityShieldV4Hook.
type Extra struct {
	DefaultPoolFeePips  uniswapv4.FeeAmount `json:"df"`
	MinFeePips          uniswapv4.FeeAmount `json:"min"`
	MaxFeePips          uniswapv4.FeeAmount `json:"max"`
	ProtocolFeeShareBps uint16              `json:"ps"`
}

// DynamicFeeOverride mirrors AdaptiveFeeHookVerifier.DynamicFeeOverride for optional
// off-chain EIP-712 hookData encoding (384 bytes: abi.encode(DynamicFeeOverride, bytes65)).
type DynamicFeeOverride struct {
	ChainID               *big.Int
	Pool                  common.Address
	PoolID                [32]byte
	FeePips               uint32
	ValidUntilBlock       uint64
	ValidUntilTimestampMs uint64
	Nonce                 uint64
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	var extra Extra
	_ = param.HookExtra.Unmarshal(&extra)
	if extra.DefaultPoolFeePips == 0 {
		extra.DefaultPoolFeePips = DefaultFallbackFeePips
	}
	return &Hook{
		Hook:  &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4LiquidityShield},
		Extra: extra,
	}
}, HookAddresses...)

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	var (
		defaultFee  *big.Int
		minFee      *big.Int
		maxFee      *big.Int
		protocolBps uint16
	)

	target := hexutil.Encode(param.HookAddress[:])
	req := param.RpcClient.NewRequest().SetContext(ctx).SetOverrides(param.Overrides)
	req.AddCall(&ethrpc.Call{ABI: hookABI, Target: target, Method: "defaultPoolFeeBps"}, []any{&defaultFee})
	req.AddCall(&ethrpc.Call{ABI: hookABI, Target: target, Method: "minFeePips"}, []any{&minFee})
	req.AddCall(&ethrpc.Call{ABI: hookABI, Target: target, Method: "maxFeePips"}, []any{&maxFee})
	req.AddCall(&ethrpc.Call{ABI: hookABI, Target: target, Method: "protocolFeeShareBps"}, []any{&protocolBps})

	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	extra := Extra{
		DefaultPoolFeePips:  uniswapv4.FeeAmount(defaultFee.Uint64()),
		MinFeePips:          uniswapv4.FeeAmount(minFee.Uint64()),
		MaxFeePips:          uniswapv4.FeeAmount(maxFee.Uint64()),
		ProtocolFeeShareBps: protocolBps,
	}
	return json.Marshal(extra)
}

// BeforeSwap simulates the permissionless calm fallback path (empty hookData -> defaultPoolFeeBps,
// zero beforeSwap/afterSwap deltas). When an off-chain EIP-712 hookData payload is wired by a
// router/solver, SwapFee can be overridden within [MinFeePips, MaxFeePips].
func (h *Hook) BeforeSwap(_ *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	fee := h.DefaultPoolFeePips
	if fee == 0 {
		fee = DefaultFallbackFeePips
	}
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   new(uint256.Int),
		DeltaUnspecified: new(uint256.Int),
		SwapFee:          fee,
	}, nil
}
