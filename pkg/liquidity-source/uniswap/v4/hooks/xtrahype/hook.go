// Package xtrahype implements XtraHook, the Uniswap v4 hook of Xtrahype's own pools on Kinetiq Elysium: a dynamic LP
// fee set in beforeSwap (no hook fee, no return deltas, no liquidity hooks). The fee of a swap is the largest of the
// pool's base fee; its size fee once the swap's specified amount reaches the threshold; and its drift fee (the gap to
// a reference price plus a margin) when the pool is off the reference by more than a tolerance and the swap moves it
// toward the reference. With no answer from the reference the pool's maximum fee applies both ways (the live reference,
// XtraHookReference, answers from an outside pool's time-weighted average and needs no keeper; a reference such as
// XlpHlFeed alone stops answering once its price is older than its maxAge). Capped at the pool's maximum fee. The hook's own getCurrentFee view returns the same.
package xtrahype

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// NowFn is the wall clock used when not indexing; a variable so tests can pin it.
var NowFn = func() int64 { return time.Now().Unix() }

// Extra is the hook's tracked state of a pool.
type Extra struct {
	Live bool `json:"l,omitempty"` // pools(id).live: created through the hook
	Config
	// RefOut is the reference's quote of probe0 currency0 in currency1 at the tracked block; nil when it did not
	// answer (then the chain charges the maximum fee).
	RefOut *uint256.Int `json:"r,omitempty"`
	// RefExpiry is the last unix time the reference keeps answering with RefOut (priceTime + maxAge of XlpHlFeed);
	// 0 when the reference does not say.
	RefExpiry int64 `json:"e,omitempty"`
}

// Hook embeds BaseHook by value, not the Hook interface, so a simulator survives the msgpack round trip.
type Hook struct {
	uniswapv4.BaseHook `json:"-"`
	Extra
	quoteAt int64 // the indexing clock (HookParam.QuoteAt); 0 means the wall clock
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	h := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: DexType}, quoteAt: param.QuoteAt}
	_ = param.HookExtra.Unmarshal(&h.Extra)
	return h
}, HookAddresses...)

// TracksActivity: the extra holds only chain state, so a change bumps the pool's timestamp and block.
func (h *Hook) TracksActivity() {}

type poolsResult struct {
	Live           bool
	BaseFee        *big.Int
	SizeFee        *big.Int
	MaxFee         *big.Int
	DriftTolerance *big.Int
	DriftMargin    *big.Int
	SizeThreshold0 *big.Int
	SizeThreshold1 *big.Int
	Oracle         common.Address
	Probe0         *big.Int
}

// Track reads pools(id) from the hook, then the reference's quote for probe0 and, where the reference has them
// (XlpHlFeed), priceTime and maxAge. A pinned read that fails is retried at the latest block (on Elysium, an
// Arbitrum Orbit chain, Multicall3 reports the parent chain's block number).
func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	h.Extra = Extra{}
	if param.Pool == nil || len(param.Pool.Tokens) < 2 {
		return json.Marshal(h.Extra)
	}
	extra, err := read(ctx, param, param.BlockNumber)
	if err != nil && param.BlockNumber != nil {
		extra, err = read(ctx, param, nil)
	}
	if err != nil {
		return nil, err
	}
	h.Extra = extra
	return json.Marshal(h.Extra)
}

func read(ctx context.Context, param *uniswapv4.HookParam, block *big.Int) (Extra, error) {
	var cfg poolsResult
	req := param.RpcClient.NewRequest().SetContext(ctx).SetOverrides(param.Overrides)
	if block != nil {
		req.SetBlockNumber(block)
	}
	if _, err := req.AddCall(&ethrpc.Call{ABI: xtraHookABI, Target: hexutil.Encode(param.HookAddress[:]),
		Method: "pools", Params: []any{common.HexToHash(param.Pool.Address)}}, []any{&cfg}).Aggregate(); err != nil {
		return Extra{}, err
	}
	if !cfg.Live {
		return Extra{}, nil
	}
	extra := Extra{Live: true, Config: Config{
		BaseFee:        uint32(cfg.BaseFee.Uint64()),
		SizeFee:        uint32(cfg.SizeFee.Uint64()),
		MaxFee:         uint32(cfg.MaxFee.Uint64()),
		DriftTolerance: uint32(cfg.DriftTolerance.Uint64()),
		DriftMargin:    uint32(cfg.DriftMargin.Uint64()),
		SizeThreshold0: uint256.MustFromBig(cfg.SizeThreshold0),
		SizeThreshold1: uint256.MustFromBig(cfg.SizeThreshold1),
		HasOracle:      cfg.Oracle != (common.Address{}),
		Probe0:         uint256.MustFromBig(cfg.Probe0),
	}}
	if !extra.HasOracle {
		return extra, nil
	}

	// The pool's tokens are the hook's _erc20 currencies: a native currency is tracked as its wrapped token.
	var (
		refOut    *big.Int
		priceTime uint64
		maxAge    uint32
		oracle    = hexutil.Encode(cfg.Oracle[:])
	)
	req = param.RpcClient.NewRequest().SetContext(ctx).SetOverrides(param.Overrides)
	if block != nil {
		req.SetBlockNumber(block)
	}
	res, err := req.AddCall(&ethrpc.Call{ABI: priceOracleABI, Target: oracle, Method: "quote",
		Params: []any{common.HexToAddress(param.Pool.Tokens[0].Address), common.HexToAddress(param.Pool.Tokens[1].Address),
			cfg.Probe0}}, []any{&refOut}).
		AddCall(&ethrpc.Call{ABI: priceOracleABI, Target: oracle, Method: "priceTime"}, []any{&priceTime}).
		AddCall(&ethrpc.Call{ABI: priceOracleABI, Target: oracle, Method: "maxAge"}, []any{&maxAge}).
		TryAggregate()
	if err != nil {
		return Extra{}, err
	}
	if res.Result[0] && refOut != nil && refOut.Sign() > 0 {
		extra.RefOut = uint256.MustFromBig(refOut)
		if res.Result[1] && res.Result[2] && priceTime != 0 {
			extra.RefExpiry = int64(priceTime) + int64(maxAge)
		}
	}
	return extra, nil
}

// NextTrackAt re-tracks the pool every retrackSeconds, so the reference's price never lags by more than that even if
// its update log is missed.
func (h *Hook) NextTrackAt(param *uniswapv4.HookParam) int64 {
	if param.TrackedAt == 0 {
		return 0
	}
	return param.TrackedAt + retrackSeconds
}

func (h *Hook) CloneState() uniswapv4.Hook {
	cloned := *h
	return &cloned
}

// refOut is the reference's answer the chain would see at the quote's time: none once it has expired (with a margin
// when quoting live, so a route still holds when it lands).
func (h *Hook) refOut() *big.Int {
	if h.RefOut == nil {
		return nil
	}
	if h.RefExpiry != 0 {
		now := h.quoteAt
		if now == 0 {
			now = NowFn() + staleMarginSeconds
		}
		if now > h.RefExpiry {
			return nil
		}
	}
	return h.RefOut.ToBig()
}

// BeforeSwap sets the swap's LP fee as XtraHook.beforeSwap does. Swaps execute exact-in, so the size threshold is
// that of the input currency. CalcIn does not know the input yet: it charges the size fee once the output, valued at
// the pool's price, reaches half the threshold (never less than the chain charges, short of a 2x price impact).
func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if !h.Live {
		return nil, ErrPoolNotLive
	}
	sqrtP := params.SqrtPriceX96.ToBig()
	specified := params.AmountSpecified
	if !params.CalcOut {
		specified = inputAtPrice(params.AmountSpecified, sqrtP, params.ZeroForOne)
		specified.Lsh(specified, 1)
	}
	fee := h.currentFee(params.ZeroForOne, specified, params.ZeroForOne, sqrtP, h.refOut())
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   bignumber.ZeroBI,
		DeltaUnspecified: bignumber.ZeroBI,
		SwapFee:          uniswapv4.FeeAmount(fee) | uniswapv4.OverrideFeeFlag,
		Gas:              hookGas,
	}, nil
}

// inputAtPrice values an output amount in the input currency at the pool's price, no impact: token1 per token0 is
// sqrtP^2 / 2^192.
func inputAtPrice(amountOut, sqrtP *big.Int, zeroForOne bool) *big.Int {
	p2 := new(big.Int).Mul(sqrtP, sqrtP)
	in := new(big.Int)
	if p2.Sign() == 0 {
		return in
	}
	if zeroForOne {
		in.Lsh(amountOut, 192)
		return in.Quo(in, p2)
	}
	in.Mul(amountOut, p2)
	return in.Rsh(in, 192)
}
