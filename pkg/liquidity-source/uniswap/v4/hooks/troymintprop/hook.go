package troymintprop

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Hook prices Troy Mint markets: a v4 pool of an issuer's token against a quote currency with no
// liquidity. beforeSwap takes the whole swap: a buy mints the token at the feed's mark plus a spread,
// a sell burns it at the mark minus the spread, paid from the issuer vault's ERC-6909 quote claims.
// The spread is openBps while the US cash session is open (Mon-Fri, openMin..closeMin UTC) and
// closedBps otherwise; Troy keeps troyCutBps of it, which the vault books (a buy) or pays (a sell).
// Swaps revert on a paused market, a stale mark (markPx 0), a zero side, a swap above maxSwapQuote, a
// block above maxBlockQuote, a mint above maxSupply and a sell the float cannot pay.
type Hook struct {
	uniswapv4.BaseHook `json:"-"`

	Market Market `json:"mk"`
	State  State  `json:"st"`

	// Immutable once the market is registered; kept so Track reads everything in one multicall.
	Feed  common.Address `json:"fd"`
	Vault common.Address `json:"v"`
	Token common.Address `json:"tk"`

	// quoteAt is the indexing clock (HookParam.QuoteAt); 0 means the wall clock.
	quoteAt    int64
	staleCheck bool
}

// SwapInfo is the settled trade UpdateBalance applies.
type SwapInfo struct {
	Buy      bool        `json:"b"`
	Tokens   uint256.Int `json:"t"`
	QuoteAmt uint256.Int `json:"q"`
	Mid      uint256.Int `json:"m"`
	Cut      uint256.Int `json:"c"`
}

type marketRPC struct {
	Vault         common.Address
	Token         common.Address
	Asset         uint32
	TokenIs0      bool
	TokenDec      uint8
	QuoteDec      uint8
	OpenBps       uint16
	ClosedBps     uint16
	Paused        bool
	Set           bool
	MaxSwapQuote  *big.Int
	MaxBlockQuote *big.Int
	MaxSupply     *big.Int
}

type blockUseRPC struct {
	Blk  uint64
	Used *big.Int
}

type tickRPC struct {
	Mark   uint64
	Oracle uint64
	BidSz  uint64
	AskSz  uint64
	At     *big.Int
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	hook := &Hook{
		BaseHook: uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4TroyMintProp},
	}
	_ = param.HookExtra.Unmarshal(hook)
	hook.quoteAt = param.QuoteAt
	hook.staleCheck = param.StaleCheck
	return hook
}, HookAddresses...)

// TracksActivity: hX holds only chain state, so a changed hX (a new mark) bumps Timestamp/BlockNumber.
func (h *Hook) TracksActivity() {}

// NextTrackAt asks for a refresh refreshSecs after the last one: the mark moves with each feed push,
// which emits nothing on the pool.
func (h *Hook) NextTrackAt(param *uniswapv4.HookParam) int64 {
	if param == nil || param.TrackedAt == 0 {
		return 0
	}
	return param.TrackedAt + refreshSecs
}

func (h *Hook) LivenessInterval() time.Duration { return livenessInterval }

// AllowEmptyTicks: the pool has no v4 liquidity; the whole input is consumed in BeforeSwap.
func (h *Hook) AllowEmptyTicks() bool { return true }

// GetReserves reports, in pool order, the float on the quote side (what sellers can be paid) and on
// the token side the supply left under maxSupply, or without a cap the tokens the float buys at mark.
func (h *Hook) GetReserves(context.Context, *uniswapv4.HookParam) (entity.PoolReserves, error) {
	var tokens uint256.Int
	if !h.Market.MaxSupply.IsZero() {
		if h.Market.MaxSupply.Gt(&h.State.Outstanding) {
			tokens.Sub(&h.Market.MaxSupply, &h.State.Outstanding)
		}
	} else if h.State.Mark != 0 {
		_ = toToken(&h.Market, &tokens, &h.State.Float, h.State.Mark, bps, false)
	}
	if h.Market.TokenIs0 {
		return entity.PoolReserves{tokens.Dec(), h.State.Float.Dec()}, nil
	}
	return entity.PoolReserves{h.State.Float.Dec(), tokens.Dec()}, nil
}

// Track reads the market, its block usage, Troy's cut and session, the token supply outstanding, the
// vault's float, the feed's mark (and its tick time and max age, for staleness) and the block number
// the hook sees, in one multicall at the tracked block. The feed, vault and token addresses are fixed
// at registration and read once.
func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	poolID := common.HexToHash(param.Pool.Address)
	hookAddr := hexutil.Encode(param.HookAddress[:])
	if h.Feed == (common.Address{}) || h.Vault == (common.Address{}) || h.Token == (common.Address{}) {
		var mk marketRPC
		if _, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
			SetOverrides(param.Overrides).
			AddCall(&ethrpc.Call{ABI: troyMintABI, Target: hookAddr, Method: "feed"}, []any{&h.Feed}).
			AddCall(&ethrpc.Call{ABI: troyMintABI, Target: hookAddr, Method: "markets",
				Params: []any{poolID}}, []any{&mk}).
			Aggregate(); err != nil {
			return nil, fmt.Errorf("failed to read troymint market: %w", err)
		} else if !mk.Set {
			return nil, ErrNotRegistered
		}
		h.Vault, h.Token, h.Market.Asset = mk.Vault, mk.Token, mk.Asset
	}
	quote, err := h.quoteCurrency(param)
	if err != nil {
		return nil, err
	}
	pm, err := poolManager(param)
	if err != nil {
		return nil, err
	}

	var (
		mk       marketRPC
		use      blockUseRPC
		cutBps   uint16
		openMin  uint16
		closeMin uint16
		out      *big.Int
		float    *big.Int
		blockNum *big.Int
		mark     uint64
		tick     tickRPC
		maxAge   uint32
		feedAddr = hexutil.Encode(h.Feed[:])
		quoteID  = new(big.Int).SetBytes(quote[:])
	)
	resp, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
		SetOverrides(param.Overrides).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: hookAddr, Method: "markets",
			Params: []any{poolID}}, []any{&mk}).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: hookAddr, Method: "blockUse",
			Params: []any{poolID}}, []any{&use}).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: hookAddr, Method: "troyCutBps"}, []any{&cutBps}).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: hookAddr, Method: "openMin"}, []any{&openMin}).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: hookAddr, Method: "closeMin"}, []any{&closeMin}).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: hookAddr, Method: "outstanding",
			Params: []any{h.Token}}, []any{&out}).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: hexutil.Encode(pm[:]), Method: "balanceOf",
			Params: []any{h.Vault, quoteID}}, []any{&float}).
		AddCall(&ethrpc.Call{ABI: abi.Multicall3ABI, Target: multicall3,
			Method: abi.Multicall3GetBlockNumber}, []any{&blockNum}).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: feedAddr, Method: "markPx",
			Params: []any{h.Market.Asset}}, []any{&mark}).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: feedAddr, Method: "ticks",
			Params: []any{h.Market.Asset}}, []any{&tick}).
		AddCall(&ethrpc.Call{ABI: troyMintABI, Target: feedAddr, Method: "maxAge"}, []any{&maxAge}).
		TryBlockAndAggregate()
	if err != nil {
		return nil, fmt.Errorf("failed to track troymint: %w", err)
	} else if len(resp.Result) != 11 {
		return nil, ErrUnexpectedResponse
	}
	for i := range 8 {
		if !resp.Result[i] {
			return nil, ErrUnexpectedResponse
		}
	}
	if mk.MaxSwapQuote == nil || mk.MaxBlockQuote == nil || mk.MaxSupply == nil || use.Used == nil ||
		out == nil || float == nil || blockNum == nil {
		return nil, ErrUnexpectedResponse
	} else if mk.Vault != h.Vault || mk.Token != h.Token || mk.Asset != h.Market.Asset {
		return nil, ErrUnexpectedResponse // fixed at registration
	}

	h.Market = Market{Asset: mk.Asset, TokenIs0: mk.TokenIs0, TokenDec: mk.TokenDec, QuoteDec: mk.QuoteDec,
		OpenBps: mk.OpenBps, ClosedBps: mk.ClosedBps, Paused: mk.Paused, Set: mk.Set}
	h.Market.MaxSwapQuote.SetFromBig(mk.MaxSwapQuote)
	h.Market.MaxBlockQuote.SetFromBig(mk.MaxBlockQuote)
	h.Market.MaxSupply.SetFromBig(mk.MaxSupply)

	h.State = State{TroyCutBps: cutBps, OpenMin: openMin, CloseMin: closeMin}
	// block.number is what the hook keys block usage by: on Elysium (an Arbitrum Orbit chain) the
	// parent chain's block, not the tracked block, so it is read as the EVM sees it (see multicall3).
	if blockNum.IsUint64() && use.Blk == blockNum.Uint64() {
		h.State.BlockUsed.SetFromBig(use.Used)
	}
	h.State.Outstanding.SetFromBig(out)
	h.State.Float.SetFromBig(float)
	// feed.markPx is a plain call: a revert reverts the swap, like a 0 (StalePrice)
	if resp.Result[8] {
		h.State.Mark = mark
	}
	if resp.Result[9] && resp.Result[10] && tick.At != nil && tick.At.IsUint64() && tick.At.Sign() > 0 {
		h.State.MarkExpiry = tick.At.Uint64() + uint64(maxAge)
		// markPx reads 0 once the tick expires: keep the last mark for indexing, which never rejects on
		// age; route finding rejects it by MarkExpiry
		if h.State.Mark == 0 {
			h.State.Mark = tick.Mark
		}
	}
	return json.Marshal(h)
}

// quoteCurrency is the pool's other currency, the vault's quote.
func (h *Hook) quoteCurrency(param *uniswapv4.HookParam) (common.Address, error) {
	if param.Pool == nil || len(param.Pool.Tokens) != 2 {
		return common.Address{}, ErrUnexpectedResponse
	}
	t0, t1 := common.HexToAddress(param.Pool.Tokens[0].Address), common.HexToAddress(param.Pool.Tokens[1].Address)
	switch h.Token {
	case t0:
		return t1, nil
	case t1:
		return t0, nil
	}
	return common.Address{}, ErrUnexpectedResponse
}

// poolManager is the PoolManager holding the vault's float as an ERC-6909 balance: the pool's own,
// else the config's, else the chain's official one.
func poolManager(param *uniswapv4.HookParam) (common.Address, error) {
	var staticExtra uniswapv4.StaticExtra
	if param.Pool != nil && json.Unmarshal([]byte(param.Pool.StaticExtra), &staticExtra) == nil &&
		staticExtra.PoolManager != nil {
		return *staticExtra.PoolManager, nil
	}
	if param.Cfg != nil {
		if common.IsHexAddress(param.Cfg.PoolManagerAddress) {
			return common.HexToAddress(param.Cfg.PoolManagerAddress), nil
		} else if pm, ok := uniswapv4.PoolManager[param.Cfg.ChainID]; ok {
			return pm, nil
		}
	}
	return common.Address{}, ErrUnexpectedResponse
}

// now is the quote clock: the indexing snapshot time when set, else the wall clock.
func (h *Hook) now() uint64 {
	if h.quoteAt > 0 {
		return uint64(h.quoteAt)
	}
	return uint64(time.Now().Unix())
}

// quote prices an exact-in swap. Route finding (StaleCheck) refuses a mark the feed will have dropped by
// the time the swap lands, and takes the wider session spread if the session may turn before then.
func (h *Hook) quote(zeroForOne bool, amountIn *uint256.Int, now uint64) (*trade, error) {
	if h.staleCheck {
		if h.State.MarkExpiry == 0 || now+staleMarginSecs > h.State.MarkExpiry {
			return nil, ErrStalePrice
		}
		now = h.worstTime(now)
	}
	return swapExactIn(&h.Market, &h.State, zeroForOne, amountIn, now)
}

// worstTime is the time with the widest spread among those the swap may see as block.timestamp.
func (h *Hook) worstTime(now uint64) uint64 {
	worst := now
	for _, t := range [2]uint64{now - clockLagSecs, now + landingSecs} {
		if spreadAt(&h.Market, &h.State, t) > spreadAt(&h.Market, &h.State, worst) {
			worst = t
		}
	}
	return worst
}

func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if params.AmountSpecified == nil || params.AmountSpecified.Sign() <= 0 {
		return nil, ErrZeroAmount
	}
	now := h.now()
	amountIn := params.AmountSpecified
	if !params.CalcOut { // exact-out only reverses exact-in: the min input buying AmountSpecified
		var err error
		if amountIn, err = h.amountIn(params.ZeroForOne, params.AmountSpecified, now); err != nil {
			return nil, err
		}
	}
	t, err := h.quote(params.ZeroForOne, amountIn, now)
	if err != nil {
		return nil, err
	}
	out, gas := &t.quoteAmt, gasSell
	if t.buy {
		out, gas = &t.tokens, gasBuy
	}
	r := &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   new(uint256.Int),
		DeltaUnspecified: new(uint256.Int),
		Gas:              gas,
		SwapInfo:         &SwapInfo{Buy: t.buy, Tokens: t.tokens, QuoteAmt: t.quoteAmt, Mid: t.mid, Cut: t.cut},
	}
	// the hook takes the whole swap, so the pool itself swaps nothing
	if params.CalcOut {
		r.DeltaSpecified.Set(amountIn)
		r.DeltaUnspecified.Neg(out)
	} else {
		r.DeltaSpecified.Neg(params.AmountSpecified)
		r.DeltaUnspecified.Set(amountIn)
	}
	return r, nil
}

// amountIn is the min input whose floored output reaches amountOut: the exact-in price inverted, rounded up.
func (h *Hook) amountIn(zeroForOne bool, amountOut *uint256.Int, now uint64) (*uint256.Int, error) {
	if h.State.Mark == 0 {
		return nil, ErrStalePrice
	}
	if h.staleCheck {
		now = h.worstTime(now)
	}
	spread := spreadAt(&h.Market, &h.State, now)
	in := new(uint256.Int)
	if zeroForOne != h.Market.TokenIs0 { // buy: quote in
		return in, toQuote(&h.Market, in, amountOut, h.State.Mark, bps+spread, true)
	}
	return in, toToken(&h.Market, in, amountOut, h.State.Mark, bps-spread, true)
}

func (h *Hook) CloneState() uniswapv4.Hook {
	cloned := *h // all state is held by value
	return &cloned
}

// UpdateBalance moves the supply outstanding, the vault's float and this block's usage.
func (h *Hook) UpdateBalance(swapInfo any) {
	info, ok := swapInfo.(*SwapInfo)
	if !ok || info == nil {
		return
	}
	h.State.apply(&trade{buy: info.Buy, tokens: info.Tokens, quoteAmt: info.QuoteAmt, mid: info.Mid, cut: info.Cut})
}

var _ uniswapv4.Hook = (*Hook)(nil)
