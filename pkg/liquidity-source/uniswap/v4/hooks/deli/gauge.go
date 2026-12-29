package deli

import (
	"slices"
	"sort"

	"github.com/KyberNetwork/int256"

	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"
)

// DeliHook.afterSwap pokes DailyEpochGauge and IncentiveGauge. Each keeps its own copy of the pool's active
// liquidity, tick and initialized ticks (RangePool.State) and moves it to the pool's new price. That copy can
// disagree with the pool: it can hold ticks of positions PoolManager no longer has. A move that takes its
// liquidity below zero reverts the swap with SafeCastOverflow, so the simulator replays the move.

type gaugeTick struct {
	Index int         `json:"i"`
	Net   *int256.Int `json:"n"`
}

// gaugeState is one gauge's RangePool.State for the pool. Ticks is ascending and never changes in a swap, so
// clones share it; Liquidity is replaced, never written in place.
type gaugeState struct {
	Liquidity *uint256.Int `json:"l"`
	Tick      int          `json:"t"`
	Ticks     []gaugeTick  `json:"k,omitempty"`
	// Fresh is lastUpdated == 0: the next poke only sets Tick.
	Fresh bool `json:"f,omitempty"`
	// Lo and Hi bound the ticks read when that is not the whole range: all ticks in [Lo, Hi) are known.
	Lo *int `json:"lo,omitempty"`
	Hi *int `json:"hi,omitempty"`
}

// gaugePrice is the price pokePool reads after the swap.
type gaugePrice struct {
	tick    int  // TickMath.getTickAtSqrtPrice, which is not slot0.tick after a zeroForOne swap ending on a tick
	onPrice bool // the price is exactly tick's
}

func newGaugePrice(sqrtPrice *uint256.Int) (gaugePrice, error) {
	tick, err := v3Utils.GetTickAtSqrtRatioV2(sqrtPrice)
	if err != nil {
		return gaugePrice{}, err
	}
	var atTick uint256.Int
	if err = v3Utils.GetSqrtRatioAtTickV2(tick, &atTick); err != nil {
		return gaugePrice{}, err
	}
	return gaugePrice{tick: tick, onPrice: atTick.Eq(sqrtPrice)}, nil
}

// poke is RangePool.sync without the rewards: the state after pokePool at price p, or the error of its revert.
// The net changes are summed and applied once, so a move may cross a tick that alone would underflow.
func (g gaugeState) poke(p gaugePrice) (gaugeState, error) {
	if g.Fresh {
		g.Tick, g.Fresh = p.tick, false
		return g, nil
	} else if p.tick == g.Tick {
		return g, nil
	}

	// Moving left crosses the ticks in (p.tick, g.Tick], and p.tick too when the price is exactly on it.
	// Moving right crosses those in (g.Tick, p.tick].
	left := p.tick < g.Tick
	from, to := g.Tick+1, p.tick+1
	if left {
		from, to = p.tick+1, g.Tick+1
		if p.onPrice {
			from--
		}
	}
	if g.Lo != nil && from < *g.Lo || g.Hi != nil && to > *g.Hi {
		return g, ErrGaugeUnknown
	}

	start := sort.Search(len(g.Ticks), func(i int) bool { return g.Ticks[i].Index >= from })
	liquidity := g.Liquidity
	for i := start; i < len(g.Ticks) && g.Ticks[i].Index < to; i++ {
		if liquidity == g.Liquidity {
			liquidity = liquidity.Clone()
		}
		if left {
			liquidity.Sub(liquidity, (*uint256.Int)(g.Ticks[i].Net))
		} else {
			liquidity.Add(liquidity, (*uint256.Int)(g.Ticks[i].Net))
		}
	}
	// A negative sum wraps to more than 128 bits.
	if liquidity.BitLen() > 128 {
		return g, ErrGaugeLiquidity
	}
	g.Liquidity, g.Tick = liquidity, p.tick
	return g, nil
}

// gauges are the gauges a swap pokes, in poke order.
type gauges []gaugeState

func (g gauges) poke(sqrtPrice *uint256.Int) (gauges, error) {
	price, err := newGaugePrice(sqrtPrice)
	if err != nil {
		return nil, err
	}
	next := slices.Clone(g)
	for i := range next {
		if next[i], err = next[i].poke(price); err != nil {
			return nil, err
		}
	}
	return next, nil
}
