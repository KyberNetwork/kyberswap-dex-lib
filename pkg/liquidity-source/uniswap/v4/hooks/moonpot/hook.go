// Package moonpot implements MoonpotHook, the hook of the MPOT/USDC Uniswap v4 pool on Base.
//
// MPOT is backed by a USDC reserve, and the hook gives the pool a standing bid at the floor
// (reserve / supply). Per swap, the hook:
//
//   - buy (USDC in): lets the pool swap as usual, then takes feeBps of what the pool filled, in the
//     unspecified currency (MPOT out on exact-in), in afterSwap;
//   - sale (MPOT in, exact-in only): swaps the sale through the pool itself, with the pool's own
//     liquidity and fees, down to its sell limit and no further; takes feeBps of the USDC that
//     filled; sells any rest to the reserve at the floor; and returns a BeforeSwapDelta that settles
//     the whole sale, so the pool's own swap does nothing.
//
// The sell limit (sellLimitSqrtPriceX96) is where the pool, after its fee and the hook's, pays exactly
// the floor. Past it the reserve pays more than the pool, so the hook fills the rest there.
//
// This plugin models the pool part only, which is what the tracked ticks describe:
//
//   - the hook fee is the same rule in both directions: feeBps of the output of an exact-in swap;
//   - a sale that would move the pool past the tracked sell limit is refused rather than priced at
//     the floor. The floor part would return the part of the sale under one whole MPOT to the swap's
//     sender (the executor), not the trader, since a fixed hookData cannot name the trader;
//   - every mint raises the floor and so moves the sell limit towards the pool price, without a pool
//     event. A stale sell limit is therefore never tighter than the real one, and a sale between the
//     two gets at least the quote, because the floor pays more than the pool past the real limit;
//   - a sale must carry a price limit no tighter than the hook's sell limit, or the hook reverts
//     PriceLimitTooTight (it cannot leave a rest unsold). SqrtPriceLimit sends the widest limit, as
//     Uniswap's V4Router does; amountOutMin protects the trader.
package moonpot

import (
	"context"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type Extra struct {
	Tracked bool `json:"tr,omitempty"`
	// FeeBps is the hook's own fee (feeBps(), immutable, at most 100).
	FeeBps uint64 `json:"f,omitempty"`
	// TokenIsCurrency0: MPOT is currency0, so a zeroForOne swap is a sale (MPOT in).
	TokenIsCurrency0 bool `json:"t0,omitempty"`
	// SellLimit is sellLimitSqrtPriceX96(key) at the tracked block.
	SellLimit *uint256.Int `json:"sl,omitempty"`
}

type Hook struct {
	uniswapv4.Hook `json:"-"`
	Extra
}

var _ uniswapv4.HookPriceLimitProvider = (*Hook)(nil)

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	h := &Hook{Hook: &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4Moonpot}}
	_ = param.HookExtra.Unmarshal(&h.Extra)
	return h
}, HookAddresses...)

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	p := param.Pool
	if p == nil || len(p.Tokens) != 2 {
		return nil, ErrNotTracked
	}
	var staticExtra uniswapv4.StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	key := uniswapv4.PoolKey{
		Currency0:   currency(p.Tokens[0].Address, staticExtra.IsNative[0]),
		Currency1:   currency(p.Tokens[1].Address, staticExtra.IsNative[1]),
		Fee:         big.NewInt(int64(staticExtra.Fee)),
		TickSpacing: big.NewInt(int64(staticExtra.TickSpacing)),
		Hooks:       param.HookAddress,
	}

	var (
		feeBps, sellLimit *big.Int
		tokenIsCurrency0  bool
	)
	target := param.HookAddress.Hex()
	req := param.RpcClient.NewRequest().SetContext(ctx).SetOverrides(param.Overrides)
	if param.BlockNumber != nil && param.BlockNumber.Sign() > 0 {
		req.SetBlockNumber(param.BlockNumber)
	}
	req.AddCall(&ethrpc.Call{ABI: MoonpotHookABI, Target: target, Method: "feeBps"}, []any{&feeBps}).
		AddCall(&ethrpc.Call{ABI: MoonpotHookABI, Target: target, Method: "tokenIsCurrency0"},
			[]any{&tokenIsCurrency0}).
		AddCall(&ethrpc.Call{ABI: MoonpotHookABI, Target: target, Method: "sellLimitSqrtPriceX96",
			Params: []any{key}}, []any{&sellLimit})
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}
	if feeBps == nil || !feeBps.IsUint64() || feeBps.Uint64() >= bps || sellLimit == nil {
		return nil, ErrBadState
	}

	h.Extra = Extra{
		Tracked:          true,
		FeeBps:           feeBps.Uint64(),
		TokenIsCurrency0: tokenIsCurrency0,
		SellLimit:        uint256.MustFromBig(sellLimit),
	}
	return json.Marshal(h.Extra)
}

func currency(addr string, isNative bool) common.Address {
	if isNative {
		return common.Address{}
	}
	return common.HexToAddress(addr)
}

// isSale reports whether a swap in this direction sells MPOT.
func (h *Hook) isSale(zeroForOne bool) bool {
	return zeroForOne == h.TokenIsCurrency0
}

// BeforeSwap inverts the hook fee for CalcAmountIn: the swap is executed exact-in, where the fee is
// taken from the output, so the pool must produce the smallest gross output that still leaves the
// requested amount after the fee.
func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if !h.Tracked {
		return nil, ErrNotTracked
	}
	deltaSpecified := new(uint256.Int)
	if !params.CalcOut {
		h.grossFor(deltaSpecified, params.AmountSpecified)
		deltaSpecified.Sub(deltaSpecified, params.AmountSpecified)
	}
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   deltaSpecified,
		DeltaUnspecified: new(uint256.Int),
	}, nil
}

// AfterSwap takes the hook fee from the output of an exact-in swap, and refuses a sale that moves the
// pool past the sell limit.
func (h *Hook) AfterSwap(params *uniswapv4.AfterSwapParams) (*uniswapv4.AfterSwapResult, error) {
	if !h.Tracked || h.SellLimit == nil {
		return nil, ErrNotTracked
	}
	if h.isSale(params.ZeroForOne) && params.SqrtPriceX96After != nil {
		after := params.SqrtPriceX96After
		if params.ZeroForOne && after.Lt(h.SellLimit) || !params.ZeroForOne && after.Gt(h.SellLimit) {
			return nil, ErrBeyondSellLimit
		}
	}
	hookFee := new(uint256.Int)
	if params.CalcOut {
		h.fee(hookFee, params.AmountOut)
	}
	return &uniswapv4.AfterSwapResult{HookFee: hookFee}, nil
}

// SqrtPriceLimit sends the widest limit on a sale: the hook refuses one tighter than its sell limit.
func (h *Hook) SqrtPriceLimit(zeroForOne bool) *uint256.Int {
	if !h.Tracked || !h.isSale(zeroForOne) {
		return nil
	}
	if zeroForOne {
		return minSqrtPriceLimit
	}
	return maxSqrtPriceLimit
}

func (h *Hook) CloneState() uniswapv4.Hook {
	cloned := *h
	return &cloned
}

// fee sets dst to amount * feeBps / 10_000, rounded down as MoonpotHook._payFee does.
func (h *Hook) fee(dst, amount *uint256.Int) *uint256.Int {
	return dst.Div(dst.Mul(amount, uint256.NewInt(h.FeeBps)), uBps)
}

// grossFor is the smallest gross output g with g - fee(g) >= net.
//
// g0 = ceil(net * bps / keep) always qualifies, since g0 - fee(g0) >= g0 * keep / bps >= net. The fee
// rounds down by less than one unit, so g - fee(g) <= g * keep / bps + 1, and no g below
// (net - 1) * bps / keep qualifies: the answer is at most bps / keep + 1 under g0, i.e. 2 for any fee
// up to 50%.
func (h *Hook) grossFor(dst, net *uint256.Int) *uint256.Int {
	var fee, kept, prev uint256.Int
	keep := uint256.NewInt(bps - h.FeeBps)
	dst.Mul(net, uBps)
	dst.Add(dst, prev.SubUint64(keep, 1)).Div(dst, keep)
	for range 3 {
		if dst.IsZero() {
			break
		}
		prev.SubUint64(dst, 1)
		if kept.Sub(&prev, h.fee(&fee, &prev)); kept.Lt(net) {
			break
		}
		dst.Set(&prev)
	}
	return dst
}
