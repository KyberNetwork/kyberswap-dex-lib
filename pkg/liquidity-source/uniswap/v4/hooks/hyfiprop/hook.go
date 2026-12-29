package hyfiprop

import (
	"context"
	"fmt"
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

// Hook prices HyFi pairs. HyFi is a v4 hook, but we execute through swapExactInDirect, which prices
// with the same code (HyFi._priceTrade) and skips the PoolManager and its protocol fee. The pool
// holds no v4 liquidity. Each book side is an updater-pushed ladder of up to 68 ticks; a trade only
// moves that side's cursor. The staleness fee is quoted as 0: a book update resets it before the
// swap lands. The output is paid from the contract's token balances, shared across pairs.
type Hook struct {
	uniswapv4.Hook `json:"-"`

	Cfg       PairConfig        `json:"c"`
	Tip       uint256.Int       `json:"p"` // HyFi's tip word
	Progress  uint256.Int       `json:"g"` // effective progress word (expectedProgress)
	Ticks     [2][2]uint256.Int `json:"k"` // tail words (wordA, wordB) of bid and ask
	Inventory [2]uint256.Int    `json:"i"` // contract balance of currency0/1

	staleCheck bool
}

// SwapInfo is what UpdateBalance needs to advance the walked side and move the inventory.
type SwapInfo struct {
	ZeroForOne    bool        `json:"z"`
	IsSellingBase bool        `json:"sb"`
	Cur           uint64      `json:"c"`
	Left          uint256.Int `json:"l"`
	AmountIn      uint256.Int `json:"in"`
	AmountOut     uint256.Int `json:"out"`
}

type pairConfigRPC struct {
	TickWidth    *uint256.Int `abi:"tickWidth"`
	BaseLiqUnit  *uint256.Int `abi:"baseLiqUnit"`
	FeePerSecond *uint32      `abi:"feePerSecond"` // uint24
	BaseIsC0     bool         `abi:"baseIsCurrency0"`
	ExpireAfter  uint8        `abi:"expireAfterSecs"`
}

type bookRPC struct {
	Data struct {
		Tip      *uint256.Int
		Progress *uint256.Int
		Bid      sideRPC
		Ask      sideRPC
	}
}

type sideRPC struct {
	WordA *uint256.Int
	WordB *uint256.Int
}

var _ = uniswapv4.RegisterHooksFactory(func(param *uniswapv4.HookParam) uniswapv4.Hook {
	hook := &Hook{
		Hook: &uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4HyFiProp},
	}
	_ = param.HookExtra.Unmarshal(hook)
	hook.staleCheck = param.StaleCheck
	return hook
}, HookAddresses...)

// TracksActivity: hX holds only chain state, so a changed hX bumps Timestamp/BlockNumber and the
// pool stays active while the book moves, even with no log on the pool.
func (h *Hook) TracksActivity() {}

// AllowEmptyTicks: the pool has no v4 liquidity; the whole input is consumed in BeforeSwap.
func (h *Hook) AllowEmptyTicks() bool { return true }

func (h *Hook) GetReserves(context.Context, *uniswapv4.HookParam) (entity.PoolReserves, error) {
	return entity.PoolReserves{h.Inventory[0].Dec(), h.Inventory[1].Dec()}, nil
}

// Track reads the config, the book and the contract balances in one multicall, so they come from
// a single block.
//
// A native currency is paid out of the contract's ETH balance, which the dex's Multicall3 reads.
// The pool lists the wrapped native in its place, whose balance the contract does not pay from.
func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	if len(param.Pool.Tokens) != 2 {
		return nil, ErrUnexpectedResponse
	}
	var staticExtra uniswapv4.StaticExtra
	if err := json.Unmarshal([]byte(param.Pool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	poolId := common.HexToHash(param.Pool.Address)
	hookAddr := hexutil.Encode(param.HookAddress[:])
	var cfg pairConfigRPC
	var book bookRPC
	var progress *uint256.Int
	var bals [2]*uint256.Int
	req := param.RpcClient.NewRequest().SetContext(ctx).SetBlockNumber(param.BlockNumber).
		SetOverrides(param.Overrides).
		AddCall(&ethrpc.Call{ABI: hyfiABI, Target: hookAddr, Method: "pairConfig",
			Params: []any{poolId}}, []any{&cfg}).
		AddCall(&ethrpc.Call{ABI: hyfiABI, Target: hookAddr, Method: "getBookRaw",
			Params: []any{poolId}}, []any{&book}).
		AddCall(&ethrpc.Call{ABI: hyfiABI, Target: hookAddr, Method: "expectedProgress",
			Params: []any{poolId}}, []any{&progress})
	for i := range bals {
		if staticExtra.IsNative[i] {
			req.AddCall(&ethrpc.Call{ABI: abi.Multicall3ABI, Target: param.Cfg.Multicall3Address,
				Method: abi.Multicall3GetEthBalance, Params: []any{param.HookAddress}}, []any{&bals[i]})
		} else {
			req.AddCall(&ethrpc.Call{ABI: hyfiABI, Target: param.Pool.Tokens[i].Address, Method: "balanceOf",
				Params: []any{param.HookAddress}}, []any{&bals[i]})
		}
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, fmt.Errorf("failed to track hyfi: %w", err)
	}

	data := &book.Data
	if cfg.TickWidth == nil || cfg.BaseLiqUnit == nil || cfg.FeePerSecond == nil || data.Tip == nil ||
		data.Bid.WordA == nil || data.Bid.WordB == nil || data.Ask.WordA == nil || data.Ask.WordB == nil ||
		progress == nil || bals[0] == nil || bals[1] == nil {
		return nil, ErrUnexpectedResponse
	} else if cfg.TickWidth.IsZero() {
		return nil, ErrPairNotConfigured
	}
	h.Cfg.TickWidth = *cfg.TickWidth
	h.Cfg.BaseLiqUnit = *cfg.BaseLiqUnit
	h.Cfg.FeePerSecond = uint64(*cfg.FeePerSecond)
	h.Cfg.BaseIsC0 = cfg.BaseIsC0
	h.Cfg.ExpireAfter = uint64(cfg.ExpireAfter)
	h.Tip = *data.Tip
	h.Progress = *progress
	for i, side := range [2]*sideRPC{&data.Bid, &data.Ask} {
		h.Ticks[i][0] = *side.WordA
		h.Ticks[i][1] = *side.WordB
		h.Inventory[i] = *bals[i]
	}
	return json.Marshal(h)
}

func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if params.AmountSpecified == nil || params.AmountSpecified.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}
	amt := params.AmountSpecified
	if h.staleCheck && h.expired(uint64(time.Now().Unix())) {
		return nil, ErrBookExpired
	}

	// quote prices an exact-in trade; the contract transfers the output from its balance.
	quote := func(amountIn *uint256.Int) (*SwapInfo, error) {
		res, err := h.priceExactIn(params.ZeroForOne, amountIn)
		if err != nil {
			return nil, err
		} else if res.amountOut.IsZero() {
			return nil, ErrZeroOutput
		} else if res.amountOut.Gt(&h.Inventory[outIndex(params.ZeroForOne)]) {
			return nil, ErrInsufficientInv
		}
		return &SwapInfo{ZeroForOne: params.ZeroForOne, IsSellingBase: res.isSellingBase, Cur: res.cur,
			Left: res.left, AmountIn: *amountIn, AmountOut: res.amountOut}, nil
	}

	if params.CalcOut {
		info, err := quote(amt)
		if err != nil {
			return nil, err
		}
		return &uniswapv4.BeforeSwapResult{
			DeltaSpecified:   new(uint256.Int).Set(&info.AmountIn),
			DeltaUnspecified: new(uint256.Int).Neg(&info.AmountOut),
			Gas:              gasBeforeSwap,
			SwapInfo:         info,
		}, nil
	}

	// CalcIn reverses exact-in (see uniswapv4.BeforeSwapParams): search the min amountIn.
	amountIn, err := uniswapv4.MinAmountIn(amt, nil, func(amountIn *uint256.Int) (*uint256.Int, error) {
		info, err := quote(amountIn)
		if err != nil {
			return nil, err
		}
		return &info.AmountOut, nil
	})
	if err != nil {
		return nil, err
	}
	info, err := quote(amountIn)
	if err != nil {
		return nil, err
	}
	return &uniswapv4.BeforeSwapResult{
		DeltaSpecified:   new(uint256.Int).Neg(amt),
		DeltaUnspecified: amountIn,
		Gas:              gasBeforeSwap,
		SwapInfo:         info,
	}, nil
}

// gasBeforeSwap offsets the PoolManager swap gas the v4 simulator adds on top, so the total is
// the direct swap's.
var gasBeforeSwap = gasDirect - uniswapv4.DefaultGas.BaseGas

// expired mirrors the age reverts of HyFi._priceTrade: BookExpired, and BookTooStale once the
// staleness fee would reach 100%, which only a stopped updater does.
func (h *Hook) expired(now uint64) bool {
	var t uint256.Int
	ts := t.Rsh(&h.Tip, tsShift)[0] & 0xFFFFFFFF
	if now <= ts {
		return false
	}
	age := now - ts
	return h.Cfg.ExpireAfter != 0 && age > h.Cfg.ExpireAfter || age*h.Cfg.FeePerSecond >= pips
}

// outIndex is the index of the currency the taker receives.
func outIndex(zeroForOne bool) int {
	if zeroForOne {
		return 1
	}
	return 0
}

func (h *Hook) CloneState() uniswapv4.Hook {
	cloned := *h // all state is held by value
	return &cloned
}

// UpdateBalance moves the cursor of the walked side and the contract balances.
func (h *Hook) UpdateBalance(swapInfo any) {
	info, ok := swapInfo.(*SwapInfo)
	if !ok || info == nil {
		return
	}
	side := sideAsk
	if info.IsSellingBase {
		side = sideBid
	}
	h.persistCursor(side, info.Cur, &info.Left)
	outIdx := outIndex(info.ZeroForOne)
	h.Inventory[1-outIdx].Add(&h.Inventory[1-outIdx], &info.AmountIn)
	h.Inventory[outIdx].Sub(&h.Inventory[outIdx], &info.AmountOut)
}

var _ uniswapv4.Hook = (*Hook)(nil)
