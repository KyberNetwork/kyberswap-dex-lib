package pools

import (
	"math/big"
	"math/rand"
	"reflect"
	"sort"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func randomAmtOutQuoterPool(rng *rand.Rand) (*ConcentratedPool, *MevCapturePool) {
	spacing := []int32{1, 10, 50, 100, 1000, 4988}[rng.Intn(6)]
	active := int32(rng.Intn(20_000_000) - 10_000_000)
	span := spacing * int32(20+rng.Intn(300))
	aligned := func(t int32) int32 { return t - ((t%spacing)+spacing)%spacing }

	deltas := map[int32]*big.Int{}
	liquidity := new(big.Int)
	for n := rng.Intn(10); n > 0; n-- {
		lo := aligned(active - int32(rng.Intn(int(span))))
		hi := lo + spacing*int32(1+rng.Intn(int(2*span/spacing)))
		if rng.Intn(3) == 0 {
			lo = aligned(active + 1 + int32(rng.Intn(int(span))))
			hi = lo + spacing*int32(1+rng.Intn(50))
		}
		l := new(big.Int).Lsh(big.NewInt(1+rng.Int63n(1<<30)), uint(rng.Intn(80)))
		for t, d := range map[int32]*big.Int{lo: l, hi: new(big.Int).Neg(l)} {
			if deltas[t] == nil {
				deltas[t] = new(big.Int)
			}
			deltas[t].Add(deltas[t], d)
		}
		if lo <= active && active < hi {
			liquidity.Add(liquidity, l)
		}
	}
	var ticks []Tick
	for t, d := range deltas {
		if d.Sign() != 0 {
			ticks = append(ticks, Tick{Number: t, LiquidityDelta: int256.MustFromBig(d)})
		}
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i].Number < ticks[j].Number })
	activeIdx := -1
	for i, t := range ticks {
		if t.Number <= active {
			activeIdx = i
		}
	}
	bounds := [2]int32{math.MinTick, math.MaxTick}
	if rng.Intn(2) == 0 {
		bounds = [2]int32{aligned(active - span), aligned(active+span) + spacing}
	}
	sqrtRatio := math.ToSqrtRatio(active)
	if rng.Intn(2) == 0 { // between two ticks
		sqrtRatio = new(uint256.Int).Add(sqrtRatio, math.ToSqrtRatio(active+1))
		sqrtRatio.Rsh(sqrtRatio, 1)
	}
	fee := rng.Uint64() % (1 << 58)
	state := func() *ConcentratedPoolState {
		return NewConcentratedPoolState(
			NewConcentratedPoolSwapState(sqrtRatio, uint256.MustFromBig(liquidity), activeIdx), ticks, bounds, active)
	}
	key := func(extension common.Address) *ConcentratedPoolKey {
		return NewPoolKey(common.HexToAddress("0x0000000000000000000000000000000000000000"),
			common.HexToAddress("0x0000000000000000000000000000000000000001"),
			NewPoolConfig(extension, fee, NewConcentratedPoolTypeConfig(uint32(spacing))))
	}
	mev := NewMevCapturePool(key(common.HexToAddress("0x0000000000000000000000000000000000000002")), state())
	mev.lastTick += int32(rng.Intn(5000)) - 2500
	return NewConcentratedPool(key(common.Address{}), state()), mev
}

// TestAmtOutQuotersMatchQuote quotes random concentrated pools, with and without MEV capture, on both sides
// through an amount-out quoter and through Quote, at amounts on a wide grid, at random, and around where each step of
// the quoter's walk is reached, in a shuffled order, and needs equal results and errors.
func TestAmtOutQuotersMatchQuote(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	quotes, valid, edges, marks := 0, 0, 0, 0
	for i := range testutil.Rounds(1500) {
		cp, mp := randomAmtOutQuoterPool(rng)
		for _, isToken1 := range []bool{false, true} {
			cq := NewConcentratedSwapCheckpoints(cp, isToken1)
			mq := NewMevCaptureAmtOutQuoter(mp, isToken1)
			var amounts []*uint256.Int
			for x := 1.0; x < 1e45; x *= 1.4 {
				a, _ := big.NewFloat(x).Int(nil)
				amounts = append(amounts, uint256.MustFromBig(a))
			}
			for j := 0; j < 50; j++ {
				a := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(rng.Intn(160))))
				amounts = append(amounts, uint256.MustFromBig(a))
			}
			w := &concentratedSwapCheckpoints{p: cp, isToken1: isToken1}
			w.walk()
			marks += len(w.marks)
			for _, m := range w.marks {
				for _, at := range []*uint256.Int{&m.used, &m.reach} {
					for d := int64(-2); d <= 2; d++ {
						a := new(big.Int).Add(at.ToBig(), big.NewInt(d))
						if a.Sign() > 0 {
							amounts = append(amounts, uint256.MustFromBig(a))
							edges++
						}
					}
				}
			}
			rng.Shuffle(len(amounts), func(a, b int) { amounts[a], amounts[b] = amounts[b], amounts[a] })
			for _, a := range amounts {
				for _, c := range []struct {
					q    AmtOutQuoter
					want func() (any, error)
				}{
					{cq, func() (any, error) { return cp.Quote(a, isToken1) }},
					{mq, func() (any, error) { return mp.Quote(a, isToken1) }},
				} {
					want, errWant := c.want()
					got, errGot := c.q.Quote(a)
					if !reflect.DeepEqual(errWant, errGot) {
						t.Fatalf("pool %d %v %s: errors %v, %v", i, isToken1, a, errWant, errGot)
					}
					if errWant == nil && !reflect.DeepEqual(want, any(got)) {
						t.Fatalf("pool %d %v %s: results differ:\n%+v\n%+v", i, isToken1, a, want, got)
					}
					if errWant == nil {
						valid++
					}
					quotes++
				}
			}
		}
	}
	t.Logf("%d quotes equal (%d with a result), %d around reached steps, %d marks", quotes, valid, edges, marks)
}
