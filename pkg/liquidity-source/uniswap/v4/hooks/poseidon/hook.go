package poseidon

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Hook prices Poseidon pools: ordinary concentrated-liquidity pools with a dynamic LP fee. Before
// every swap the hook reads the HyperCore mark (through its coreRead feed) and charges
//
//	fee = min(maxFee, baseFee + max(arbitrage part, storm part))
//
// where the arbitrage part is captureBps of the gap between the mark and the pool's pre-swap price,
// charged only to the side that closes it, and the storm part is slope x (book imbalance + mark speed)
// above calmBps, charged only to the side trading with it. Troy keeps cutBps of the surcharge
// (fee - baseFee): beforeSwap overrides the LP fee with fee - cut, and afterSwap mints cut pips of the
// unspecified side (the output, for the exact-in swaps routed here) to the treasury, which the
// swapper pays. A failed mark read charges the base fee.
type Hook struct {
	uniswapv4.Hook `json:"-"`

	Cfg         Config         `json:"c"`
	Sample      Sample         `json:"s"`
	Signals     Signals        `json:"g"`
	CutBps      uint16         `json:"cb"`
	HasTreasury bool           `json:"t"`
	CoreRead    common.Address `json:"r"` // immutable, kept so Track reads everything in one multicall

	// quoteAt is the indexing clock (HookParam.QuoteAt); 0 means the wall clock.
	quoteAt int64
}

// SwapInfo carries a quote's fee split to AfterSwap and the sample roll to UpdateBalance.
type SwapInfo struct {
	Cut  uint32 `json:"c"`
	Mark uint64 `json:"m"`
	Now  uint64 `json:"n"`
}

type configRPC struct {
	Asset        uint32
	BaseIs0      bool
	Dec0         uint8
	Dec1         uint8
	BaseFee      *big.Int
	MaxFee       *big.Int
	CalmBps      uint16
	Slope        uint16
	DepthBps     uint16
	ImbalanceBps uint16
	SampleSecs   uint32
	CaptureBps   uint16
}

type sampleRPC struct {
	PrevMark uint64
	PrevAt   *big.Int
	CurMark  uint64
	CurAt    *big.Int
}

type depthRPC struct {
	BidSz *big.Int
	AskSz *big.Int
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	hook := &Hook{
		Hook: &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4Poseidon},
	}
	_ = param.HookExtra.Unmarshal(hook)
	hook.quoteAt = param.QuoteAt
	return hook
}, HookAddresses...)

// TracksActivity: hX holds only chain state (config, samples, feed reads), so a changed hX bumps
// Timestamp/BlockNumber: the fee moves with every feed push even when the pool logs nothing.
func (h *Hook) TracksActivity() {}

// NextTrackAt asks for a refresh refreshSecs after the pool last changed: the mark and the book move
// with each feed push, which emits nothing on the pool.
func (h *Hook) NextTrackAt(param *uniswapv4.HookParam) int64 {
	if param == nil || param.Pool == nil || param.Pool.Timestamp == 0 {
		return 0
	}
	return param.Pool.Timestamp + refreshSecs
}

// Track reads the pool's config and speed samples, the cut, the treasury and the feed's mark and book
// depth in one multicall at the tracked block. The feed reads may fail: PoseidonHook._read treats any
// failure as no data, so the multicall tolerates them. The feed reads take the asset and depth window
// of the config tracked before; coreRead is immutable. The first track reads those first, and a
// config that changed the asset or window since is read again.
func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	if h.CoreRead == (common.Address{}) || h.Cfg.MaxFee == 0 {
		if err := h.readKeys(ctx, param); err != nil {
			return nil, err
		}
	}
	for range 2 {
		asset, depthBps := h.Cfg.Asset, h.Cfg.DepthBps
		if err := h.read(ctx, param); err != nil {
			return nil, err
		} else if h.Cfg.Asset == asset && h.Cfg.DepthBps == depthBps {
			return json.Marshal(h)
		}
	}
	return nil, ErrUnexpectedResponse
}

// readKeys reads what the feed calls need: coreRead and the pool's asset and depth window.
func (h *Hook) readKeys(ctx context.Context, param *uniswapv4.HookParam) error {
	var cfg configRPC
	hookAddr := hexutil.Encode(param.HookAddress[:])
	if _, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
		SetOverrides(param.Overrides).
		AddCall(&ethrpc.Call{ABI: poseidonABI, Target: hookAddr, Method: "coreRead"}, []any{&h.CoreRead}).
		AddCall(&ethrpc.Call{ABI: poseidonABI, Target: hookAddr, Method: "configs",
			Params: []any{common.HexToHash(param.Pool.Address)}}, []any{&cfg}).
		Aggregate(); err != nil {
		return fmt.Errorf("failed to read poseidon keys: %w", err)
	}
	h.Cfg.Asset, h.Cfg.DepthBps = cfg.Asset, cfg.DepthBps
	return nil
}

// read is the one multicall of Track.
func (h *Hook) read(ctx context.Context, param *uniswapv4.HookParam) error {
	var (
		cfg      configRPC
		sample   sampleRPC
		cutBps   uint16
		treasury common.Address
		mark     *big.Int
		depth    depthRPC
	)
	poolID := common.HexToHash(param.Pool.Address)
	hookAddr, feed := hexutil.Encode(param.HookAddress[:]), hexutil.Encode(h.CoreRead[:])
	resp, err := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
		SetOverrides(param.Overrides).
		AddCall(&ethrpc.Call{ABI: poseidonABI, Target: hookAddr, Method: "configs",
			Params: []any{poolID}}, []any{&cfg}).
		AddCall(&ethrpc.Call{ABI: poseidonABI, Target: hookAddr, Method: "samples",
			Params: []any{poolID}}, []any{&sample}).
		AddCall(&ethrpc.Call{ABI: poseidonABI, Target: hookAddr, Method: "cutBps"}, []any{&cutBps}).
		AddCall(&ethrpc.Call{ABI: poseidonABI, Target: hookAddr, Method: "treasury"}, []any{&treasury}).
		AddCall(&ethrpc.Call{ABI: poseidonABI, Target: feed, Method: "markPx",
			Params: []any{h.Cfg.Asset}}, []any{&mark}).
		AddCall(&ethrpc.Call{ABI: poseidonABI, Target: feed, Method: "depth",
			Params: []any{h.Cfg.Asset, h.Cfg.DepthBps}}, []any{&depth}).
		TryBlockAndAggregate()
	if err != nil {
		return fmt.Errorf("failed to track poseidon: %w", err)
	} else if len(resp.Result) != 6 || !resp.Result[0] || !resp.Result[1] || !resp.Result[2] || !resp.Result[3] ||
		cfg.BaseFee == nil || cfg.MaxFee == nil || sample.PrevAt == nil || sample.CurAt == nil {
		return ErrUnexpectedResponse
	}

	h.Cfg = Config{Asset: cfg.Asset, BaseIs0: cfg.BaseIs0, Dec0: cfg.Dec0, Dec1: cfg.Dec1,
		BaseFee: uint32(cfg.BaseFee.Uint64()), MaxFee: uint32(cfg.MaxFee.Uint64()), CalmBps: cfg.CalmBps,
		Slope: cfg.Slope, DepthBps: cfg.DepthBps, ImbalanceBps: cfg.ImbalanceBps, SampleSecs: cfg.SampleSecs,
		CaptureBps: cfg.CaptureBps}
	h.Sample = Sample{PrevMark: sample.PrevMark, PrevAt: sample.PrevAt.Uint64(), CurMark: sample.CurMark,
		CurAt: sample.CurAt.Uint64()}
	h.CutBps, h.HasTreasury = cutBps, treasury != (common.Address{})

	// _mark: a failed read, a 0 or a value above uint64 is no mark. _read: a depth side above uint64
	// fails the read.
	h.Signals = Signals{}
	if resp.Result[4] && mark != nil && mark.Sign() > 0 && mark.IsUint64() {
		h.Signals.Mark = mark.Uint64()
	}
	if resp.Result[5] && depth.BidSz != nil && depth.AskSz != nil && depth.BidSz.IsUint64() && depth.AskSz.IsUint64() {
		h.Signals.DepthOK, h.Signals.Bid, h.Signals.Ask = true, depth.BidSz.Uint64(), depth.AskSz.Uint64()
	}
	return nil
}

func (h *Hook) now() uint64 {
	if h.quoteAt > 0 {
		return uint64(h.quoteAt)
	}
	return uint64(time.Now().Unix())
}

// sellsBase is whether a swap in this direction sells the HyperCore asset.
func (h *Hook) sellsBase(zeroForOne bool) bool {
	return h.Cfg.BaseIs0 == zeroForOne
}

func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if h.Cfg.MaxFee == 0 {
		return nil, ErrNotConfigured
	} else if h.Cfg.BaseFee > h.Cfg.MaxFee || h.Cfg.MaxFee >= pips/2 {
		return nil, ErrInvalidFee
	} else if params.AmountSpecified == nil || params.AmountSpecified.Sign() <= 0 || params.SqrtPriceX96 == nil {
		return nil, ErrInvalidAmount
	}
	now := h.now()
	fee, cut := quoteFee(&h.Cfg, &h.Signals, &h.Sample, h.CutBps, h.HasTreasury, params.SqrtPriceX96, now,
		h.sellsBase(params.ZeroForOne))

	// CalcIn reverses exact-in: the pool must give enough output to leave AmountSpecified after the
	// afterSwap cut, so the cut grosses the output up here and AfterSwap adds nothing.
	deltaSpecified := bignumber.ZeroBI
	if !params.CalcOut && cut > 0 {
		gross := uniswapv4.GrossBeforeFee(params.AmountSpecified, big.NewInt(int64(cut)), bignumber.TenPowInt(6))
		deltaSpecified = gross.Sub(gross, params.AmountSpecified)
	}
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   deltaSpecified,
		DeltaUnspecified: bignumber.ZeroBI,
		SwapFee:          uniswapv4.FeeAmount(fee-cut) | uniswapv4.OverrideFeeFlag,
		Gas:              gasBeforeSwap,
		SwapInfo:         &SwapInfo{Cut: cut, Mark: h.Signals.Mark, Now: now},
	}, nil
}

// AfterSwap takes cut pips of the output (the unspecified side of an exact-in swap), floored.
func (h *Hook) AfterSwap(params *uniswapv4.AfterSwapParams) (*uniswapv4.AfterSwapResult, error) {
	var cut uint32
	if params.BeforeSwapResult != nil {
		if info, ok := params.BeforeSwapResult.SwapInfo.(*SwapInfo); ok && info != nil {
			cut = info.Cut
		}
	}
	if cut == 0 || !params.CalcOut || params.AmountOut == nil || params.AmountOut.Sign() <= 0 {
		return &uniswapv4.AfterSwapResult{HookFee: bignumber.ZeroBI}, nil
	}
	var take big.Int
	take.Mul(params.AmountOut, big.NewInt(int64(cut)))
	take.Quo(&take, bignumber.TenPowInt(6))
	gas := gasAfterSwap
	if take.Sign() == 0 {
		gas = 0
	}
	return &uniswapv4.AfterSwapResult{HookFee: &take, Gas: gas}, nil
}

func (h *Hook) CloneState() uniswapv4.Hook {
	cloned := *h // all state is held by value
	return &cloned
}

// UpdateBalance rolls the speed sample like beforeSwap does, once per window; a later swap in the same
// route then measures speed against it.
func (h *Hook) UpdateBalance(swapInfo any) {
	info, ok := swapInfo.(*SwapInfo)
	if !ok || info == nil || info.Mark == 0 {
		return
	}
	roll(&h.Cfg, &h.Sample, info.Mark, info.Now)
}

var _ uniswapv4.Hook = (*Hook)(nil)
