// Package refprice models "Priced to atomic reality", a propAMM Uniswap v4 hook. It prices every
// exact-input swap, inside the swap, from other on-chain sources, and fills it whole from its own
// inventory, held as PoolManager claims, or reverts. The pool has no liquidity and no LP fee.
//
// The simulator does not model the price. The tracker samples the hook's quote() view over a ladder
// of sizes in each direction, and the simulator interpolates linearly between them, because the
// output is close to linear in size. The simulator refuses above the largest sampled fill and next
// to a size the hook refuses.
package refprice

import (
	"context"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Point is one sampled size and what the hook pays for it; Out is zero where the hook refuses.
type Point struct {
	In  *uint256.Int `json:"i"`
	Out *uint256.Int `json:"o"`
}

// Side is one direction's samples, ascending by size.
type Side struct {
	Points []Point `json:"p,omitempty"`
	// RoutedIn and RoutedOut are what earlier fills of the route being built took from this side.
	RoutedIn  *uint256.Int `json:"ri,omitempty"`
	RoutedOut *uint256.Int `json:"ro,omitempty"`
}

// State is what one tracking cycle reads, all at one block. It holds only chain state: the time it
// was last confirmed is Extra "lv".
type State struct {
	Base  common.Address `json:"b"`
	Quote common.Address `json:"q"`
	// Source is the hook's price source at that block. The owner can replace it; quote() follows.
	Source    common.Address `json:"ps"`
	BaseHeld  *uint256.Int   `json:"hb"`
	QuoteHeld *uint256.Int   `json:"hq"`
	Buy       Side           `json:"bs"` // quote token in, base out
	Sell      Side           `json:"ss"`
}

type Hook struct {
	// By value: the msgpack cache cannot decode a pointer held in an embedded Hook interface.
	uniswapv4.BaseHook `json:"-"`

	State *State `json:"d,omitempty"`

	liveAt     int64 // Extra "lv": when the tracker last confirmed State
	staleCheck bool
}

type SwapInfo struct {
	Buy                 bool
	AmountIn, AmountOut *uint256.Int
}

var _ = uniswapv4.RegisterHooksFactory(newHook, HookAddresses...)

func newHook(param *uniswapv4.HookParam) uniswapv4.Hook {
	h := &Hook{BaseHook: uniswapv4.BaseHook{Exchange: valueobject.ExchangeUniswapV4RefPrice}}
	if err := param.HookExtra.Unmarshal(h); err != nil {
		h.State = nil
	}
	h.liveAt, h.staleCheck = param.TrackedAt, param.StaleCheck
	return h
}

func (h *Hook) AllowEmptyTicks() bool { return true }

// TracksActivity: a refresh that changes hX counts as pool activity, since no log does.
func (h *Hook) TracksActivity() {}

func (h *Hook) LivenessInterval() time.Duration { return livenessInterval }

func (h *Hook) NextTrackAt(*uniswapv4.HookParam) int64 { return uniswapv4.NowFn() + refreshSeconds }

func (h *Hook) Track(ctx context.Context, param *uniswapv4.HookParam) (json.RawMessage, error) {
	state, err := readState(ctx, param)
	if err != nil {
		return nil, err
	}
	h.State = state
	return json.Marshal(h)
}

// GetReserves reports the hook's claims in the pool's token order.
func (h *Hook) GetReserves(context.Context, *uniswapv4.HookParam) (entity.PoolReserves, error) {
	if h.State == nil {
		return nil, ErrNotTracked
	}
	reserves := entity.PoolReserves{h.State.BaseHeld.Dec(), h.State.QuoteHeld.Dec()}
	if !h.baseIs0() {
		reserves[0], reserves[1] = reserves[1], reserves[0]
	}
	return reserves, nil
}

func (h *Hook) baseIs0() bool { return h.State.Base.Cmp(h.State.Quote) < 0 }

// largestFill is the largest sampled size the hook fills, nil when it fills none.
func (s *Side) largestFill() *Point {
	for i := len(s.Points) - 1; i >= 0; i-- {
		if !s.Points[i].Out.IsZero() {
			return &s.Points[i]
		}
	}
	return nil
}

// segment returns the samples around index i, whose lower end is the origin for the first one. ok is
// false when nothing is known to fill between them.
func (s *Side) segment(i int) (lo, hi Point, ok bool) {
	hi = s.Points[i]
	if i == 0 {
		lo = Point{In: new(uint256.Int), Out: new(uint256.Int)}
	} else if lo = s.Points[i-1]; lo.Out.IsZero() {
		return lo, hi, false
	}
	return lo, hi, hi.Out.Gt(lo.Out)
}

// amountOut is what the hook pays for amountIn, rounded down.
func (s *Side) amountOut(amountIn *uint256.Int) (*uint256.Int, error) {
	for i, p := range s.Points {
		if p.In.Lt(amountIn) {
			continue
		} else if p.In.Eq(amountIn) && !p.Out.IsZero() {
			return p.Out.Clone(), nil
		}
		lo, hi, ok := s.segment(i)
		if !ok {
			return nil, ErrOutOfRange
		}
		var x, dx, dy uint256.Int
		x.Sub(amountIn, lo.In)
		out, _ := new(uint256.Int).MulDivOverflow(&x, dy.Sub(hi.Out, lo.Out), dx.Sub(hi.In, lo.In))
		if out.Add(out, lo.Out).IsZero() {
			return nil, ErrInvalidAmount
		}
		return out, nil
	}
	return nil, ErrOutOfRange
}

// amountIn inverts amountOut: the smallest input that pays at least amountOut.
func (s *Side) amountIn(amountOut *uint256.Int) (*uint256.Int, error) {
	for i, p := range s.Points {
		if p.Out.Lt(amountOut) {
			continue
		} else if p.Out.Eq(amountOut) {
			return p.In.Clone(), nil
		}
		lo, hi, ok := s.segment(i)
		if !ok {
			return nil, ErrOutOfRange
		}
		var y, dx, dy uint256.Int
		in := u256.MulDivUp(new(uint256.Int), y.Sub(amountOut, lo.Out), dx.Sub(hi.In, lo.In), dy.Sub(hi.Out, lo.Out))
		return in.Add(in, lo.In), nil
	}
	return nil, ErrOutOfRange
}

// checkLimits keeps the fills of one route within the largest sampled fill, in and out, because the
// hook's limits act on its holdings.
func (s *Side) checkLimits(held, amountIn, amountOut *uint256.Int) error {
	if amountOut.Gt(held) {
		return ErrInventory
	}
	if s.RoutedIn != nil {
		largest := s.largestFill()
		var in, out uint256.Int
		if in.Add(s.RoutedIn, amountIn).Gt(largest.In) || out.Add(s.RoutedOut, amountOut).Gt(largest.Out) {
			return ErrInventory
		}
	}
	return nil
}

// BeforeSwap takes the whole specified amount, so the pool's own swap runs on zero.
func (h *Hook) BeforeSwap(params *uniswapv4.BeforeSwapParams) (*uniswapv4.BeforeSwapResult, error) {
	if h.State == nil {
		return nil, ErrNotTracked
	} else if h.staleCheck && time.Now().Unix()-h.liveAt > maxAgeSeconds {
		return nil, ErrStale
	}
	amount, overflow := uint256.FromBig(params.AmountSpecified)
	if overflow || params.AmountSpecified.Sign() <= 0 {
		return nil, ErrInvalidAmount
	}
	buy := params.ZeroForOne != h.baseIs0()
	side, held := &h.State.Sell, h.State.QuoteHeld
	if buy {
		side, held = &h.State.Buy, h.State.BaseHeld
	}

	info := &SwapInfo{Buy: buy, AmountIn: amount, AmountOut: amount}
	result := &uniswapv4.BeforeSwapResult{Gas: gasBeforeSwap, SwapInfo: info}
	var err error
	if params.CalcOut {
		if info.AmountOut, err = side.amountOut(amount); err != nil {
			return nil, err
		}
		out := info.AmountOut.ToBig()
		result.DeltaSpecified, result.DeltaUnspecified = amount.ToBig(), out.Neg(out)
	} else {
		if info.AmountIn, err = side.amountIn(amount); err != nil {
			return nil, err
		}
		out := amount.ToBig()
		result.DeltaSpecified, result.DeltaUnspecified = out.Neg(out), info.AmountIn.ToBig()
	}
	if err = side.checkLimits(held, info.AmountIn, info.AmountOut); err != nil {
		return nil, err
	}
	return result, nil
}

func (h *Hook) CloneState() uniswapv4.Hook {
	cloned := *h
	if h.State != nil {
		state := *h.State
		cloned.State = &state
	}
	return &cloned
}

// UpdateBalance moves the hook's own holdings. The hook's price does not depend on them, so the
// samples stay; only what is left to fill changes.
func (h *Hook) UpdateBalance(swapInfo any) {
	info, ok := swapInfo.(*SwapInfo)
	if !ok || info == nil || h.State == nil {
		return
	}
	s := h.State
	side, paid, received := &s.Sell, &s.QuoteHeld, &s.BaseHeld
	if info.Buy {
		side, paid, received = &s.Buy, &s.BaseHeld, &s.QuoteHeld
	}
	routedIn, routedOut := info.AmountIn.Clone(), info.AmountOut.Clone()
	if side.RoutedIn != nil {
		routedIn.Add(routedIn, side.RoutedIn)
		routedOut.Add(routedOut, side.RoutedOut)
	}
	side.RoutedIn, side.RoutedOut = routedIn, routedOut
	*paid = new(uint256.Int).Sub(*paid, info.AmountOut)
	*received = new(uint256.Int).Add(*received, info.AmountIn)
}

var _ uniswapv4.Hook = (*Hook)(nil)
