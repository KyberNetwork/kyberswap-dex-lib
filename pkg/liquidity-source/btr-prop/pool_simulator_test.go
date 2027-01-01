package btrprop

import (
	"encoding/hex"
	"math/big"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	usdc = "0x754704bc059f8c67012fed69bc8a327a5aafb603"
	wmon = "0x3bd359c1119da7da1d913d1c4d2b7c461115433a"
	// Live v15 USDC leg flag word: SWAP|FLASH|COOP_ENABLED|PEGGED|CLASS_ROWS|depeg
	// code 1 (bit 9) = 942. WETH, WBTC, cbBTC read 142 (no peg bits).
	liveCoreFlags uint16 = 942
)

func pts(v ...uint64) []Point {
	res := make([]Point, len(v)/2)
	for i := range res {
		res[i] = Point{In: *uint256.NewInt(v[2*i]), Out: *uint256.NewInt(v[2*i+1])}
	}
	return res
}

// newSim builds a USDC/WMON simulator with one USDC->WMON ladder and the pool's swap gate open.
func newSim(t *testing.T, flags uint16, ladder []Point) *PoolSimulator {
	t.Helper()
	return newSimExtra(t, Extra{Flags: []uint16{flags, flags}, SwapsOpen: true, Ladders: [][]Ladder{{{}, newLadder(ladder)}, {{}, {}}}})
}

// newSimGate is newSim with the pool's swap gate closed and the executor's membership set.
func newSimGate(t *testing.T, flags uint16, gateOK bool, ladder []Point) *PoolSimulator {
	t.Helper()
	return newSimExtra(t, Extra{Flags: []uint16{flags, flags}, GateOK: gateOK, Ladders: [][]Ladder{{{}, newLadder(ladder)}, {{}, {}}}})
}

// newSimExtra builds a USDC/WMON simulator from e.
func newSimExtra(t *testing.T, e Extra) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(e)
	require.NoError(t, err)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Address: CreditPoolCore, Exchange: DexType, Type: DexType, Extra: string(extra),
		Tokens:   []*entity.PoolToken{{Address: usdc, Swappable: true, Decimals: 6}, {Address: wmon, Swappable: true, Decimals: 18}},
		Reserves: entity.PoolReserves{"1000000", "1000000"},
	}})
	require.NoError(t, err)
	return sim
}

func calc(sim *PoolSimulator, in int64) (*big.Int, error) {
	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usdc, Amount: big.NewInt(in)}, TokenOut: wmon,
	})
	if err != nil {
		return nil, err
	}
	return res.TokenAmountOut.Amount, nil
}

func TestGate(t *testing.T) {
	cases := []struct {
		name   string
		flags  uint16
		gateOK bool
		want   error
	}{
		{"live core, gate closed, not a member", liveCoreFlags, false, ErrBTRGatedCaller},
		{"live core, gate open or a member", liveCoreFlags, true, nil},
		{"live WETH", 142, true, nil},
		{"live halted WMON", 143, true, ErrBTRGated},
		{"clean", SwapEnabledBit, true, nil},
		{"halted", SwapEnabledBit | HaltBit, true, ErrBTRGated},
		{"swap disabled", 0, true, ErrBTRGated},
		// Bits 2-12 (FLASH, COOP, STALE_GRACE, PEGGED, TOKEN_EXOTIC, CLASS_ROWS, KNEE, depeg code)
		// gate no public swap.
		{"other bits do not gate", SwapEnabledBit | 0x1ffc, true, nil},
		// v12 put SWAP_ENABLED at bit 4: that word alone reads swap disabled.
		{"v12 swap bit alone", 1 << 4, true, ErrBTRGated},
		// Membership opens the pool gate only: halt and swap-disabled still revert.
		{"halted, a member", liveCoreFlags | HaltBit, true, ErrBTRGated},
		{"swap disabled, not a member", 0, false, ErrBTRGated},
	}
	for _, c := range cases {
		require.Equal(t, c.want, gate(c.flags, c.gateOK), c.name)
	}
}

func TestSelector(t *testing.T) {
	// swap_qe selector is suffix-mined; the encoder hard-codes the ABI signature.
	require.Equal(t, "01dc30b8", hex.EncodeToString(poolABI.Methods["swap_qe"].ID))
}

func TestInterpolate(t *testing.T) {
	ladder := pts(1000, 999, 2000, 1990)
	var res uint256.Int
	for _, c := range []struct {
		in   uint64
		want uint64
	}{
		{2000, 1990}, // exact sample
		{1500, 1494}, // 999 + (1990-999)*500/1000 = 1494, floor
		{500, 499},   // below the first sample: min(extension 999-ceil(500*991/1000)=503, proportional 499)
		{1, 0},
	} {
		require.NoError(t, interpolate(ladder, uint256.NewInt(c.in), &res))
		require.Equal(t, c.want, res.Uint64(), c.in)
	}
	// A fixed cost makes the head convex: the extension must not go negative.
	require.NoError(t, interpolate(pts(1000, 100, 2000, 1000), uint256.NewInt(100), &res))
	require.True(t, res.IsZero())
	// Past the last sample the pool caps output but still takes the input.
	require.Equal(t, ErrBTRAmountTooLarge, interpolate(ladder, uint256.NewInt(2001), &res))
}

// The live curve is concave, so the first segment extended backwards sits above
// it at dust (+145 bps USDC>WMON, +101 bps WMON>USDC measured) and only the line
// from the origin stays below. Without the min() this fails at every dust size.
func TestInterpolateDustNotAboveConcaveCurve(t *testing.T) {
	const b = 1_000_000
	exact := func(x uint64) uint64 { return x * b / (x + b) } // concave, exact(0) = 0
	var ladder []Point
	for _, x := range []uint64{100_000, 200_000, 400_000} {
		ladder = append(ladder, Point{In: *uint256.NewInt(x), Out: *uint256.NewInt(exact(x))})
	}
	var res uint256.Int
	for _, x := range []uint64{1, 7, 100, 1000, 9999, 50_000, 99_999} {
		require.NoError(t, interpolate(ladder, uint256.NewInt(x), &res))
		require.LessOrEqual(t, res.Uint64(), exact(x), "overquote at dust x=%d", x)
	}
}

func TestCalcAmountOutGated(t *testing.T) {
	sim := newSimGate(t, liveCoreFlags, false, pts(1000, 999))
	_, err := calc(sim, 100)
	require.Equal(t, ErrBTRGatedCaller, err)
	require.True(t, sim.GetMetaInfo("", "").(PoolMeta).Gated)
}

// A core with its swap gate closed still quotes when the executor is a member.
func TestCalcAmountOutGatedInGate(t *testing.T) {
	sim := newSimGate(t, liveCoreFlags, true, pts(1000, 999))
	out, err := calc(sim, 100)
	require.NoError(t, err)
	require.Equal(t, "99", out.String())
	require.False(t, sim.GetMetaInfo("", "").(PoolMeta).Gated)
}

func TestCalcAmountOutBounds(t *testing.T) {
	sim := newSim(t, SwapEnabledBit, pts(1000, 999, 2000, 1990))
	out, err := calc(sim, 1500)
	require.NoError(t, err)
	require.Equal(t, "1494", out.String())

	_, err = calc(sim, 2001)
	require.Equal(t, ErrBTRAmountTooLarge, err)
	_, err = calc(sim, 0)
	require.Equal(t, ErrBTRInvalidAmount, err)
	// Dust below the fixed cost fills nothing.
	_, err = calc(newSim(t, SwapEnabledBit, pts(1000, 100, 2000, 1000)), 100)
	require.Equal(t, ErrBTRNoFill, err)

	// The reverse pair has no ladder.
	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: wmon, Amount: big.NewInt(1000)}, TokenOut: usdc,
	})
	require.Equal(t, ErrBTRNoRoute, err)
}

// A second swap on the same pair must price along the curve, and a clone must
// not leak into the original: split routes would otherwise reuse the best
// segment for every leg.
func TestUpdateBalanceContinuesCurve(t *testing.T) {
	sim := newSim(t, SwapEnabledBit, pts(1000, 990, 2000, 1900)) // slope drops from 0.99 to 0.91
	first, err := calc(sim, 1000)
	require.NoError(t, err)
	whole, err := calc(sim, 2000)
	require.NoError(t, err)

	cloned := sim.CloneState().(*PoolSimulator)
	cloned.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: usdc, Amount: big.NewInt(1000)},
		TokenAmountOut: pool.TokenAmount{Token: wmon, Amount: first},
	})
	second, err := calc(cloned, 1000)
	require.NoError(t, err)
	require.Equal(t, whole.Int64(), first.Int64()+second.Int64(), "two halves must equal one whole swap")
	require.Less(t, second.Int64(), first.Int64())

	again, err := calc(sim, 1000)
	require.NoError(t, err)
	require.Equal(t, first, again, "UpdateBalance on the clone changed the original")
	require.Equal(t, "1000000", sim.Info.Reserves[0].String())
	require.Equal(t, "1001000", cloned.Info.Reserves[0].String())

	_, err = calc(cloned, 1001) // 1000 used + 1001 exceeds the last sample
	require.Equal(t, ErrBTRAmountTooLarge, err)
}

func TestNewPoolSimulatorRejectsUntrackedPool(t *testing.T) {
	_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Tokens: []*entity.PoolToken{{Address: usdc}, {Address: wmon}}, Extra: "{}",
	}})
	require.Equal(t, ErrBTRBadState, err)
}

// The snapshot age bound is MaxAge: older ladders quote marks the keeper has moved.
func TestNewPoolSimulatorStaleCheckMaxAge(t *testing.T) {
	extra, err := json.Marshal(Extra{Flags: []uint16{SwapEnabledBit, SwapEnabledBit}})
	require.NoError(t, err)
	build := func(age time.Duration, staleCheck bool) error {
		_, err := NewPoolSimulator(pool.FactoryParams{
			EntityPool: entity.Pool{
				Address: CreditPoolCore, Exchange: DexType, Type: DexType, Extra: string(extra),
				Timestamp: time.Now().Add(-age).Unix(),
				Tokens:    []*entity.PoolToken{{Address: usdc, Swappable: true}, {Address: wmon, Swappable: true}},
				Reserves:  entity.PoolReserves{"1", "1"},
			},
			Opts: pool.FactoryOpts{StaleCheck: staleCheck},
		})
		return err
	}
	require.NoError(t, build(MaxAge-time.Second, true))
	require.Equal(t, ErrBTRBadState, build(MaxAge+2*time.Second, true))
	require.NoError(t, build(MaxAge+2*time.Second, false)) // check is opt-in
}

// Swaps on different pairs that share a token draw on the same inventory. A
// route that sells A>C and then B>C must price the B>C leg after the C already
// taken, not from the first sample: on the live core, splitting USDC>WMON over
// USDC>cbBTC>WMON paths was quoted 2.5% above what the chain delivered.
func TestUpdateBalanceSharesOutputToken(t *testing.T) {
	const c = "0x0555e30da8f98308edb960aa94c0db47230d2b9c"
	extra, err := json.Marshal(Extra{
		Flags: []uint16{SwapEnabledBit, SwapEnabledBit, SwapEnabledBit}, SwapsOpen: true,
		Ladders: [][]Ladder{
			{{}, {}, newLadder(pts(1000, 990, 2000, 1900))},
			{{}, {}, newLadder(pts(500, 1000, 1000, 1900))},
			{{}, {}, {}},
		},
	})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Address: CreditPoolCore, Exchange: DexType, Type: DexType, Extra: string(extra),
		Tokens:   []*entity.PoolToken{{Address: usdc}, {Address: wmon}, {Address: c}},
		Reserves: entity.PoolReserves{"1", "1", "1"},
	}})
	require.NoError(t, err)
	quoteBC := func(s *PoolSimulator) string {
		res, err := s.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: wmon, Amount: big.NewInt(100)}, TokenOut: c,
		})
		require.NoError(t, err)
		return res.TokenAmountOut.Amount.String()
	}
	require.Equal(t, "200", quoteBC(sim)) // below the first sample: min(1000-ceil(400*900/500)=280, 1000*100/500=200)

	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: usdc, Amount: big.NewInt(1000)},
		TokenAmountOut: pool.TokenAmount{Token: c, Amount: big.NewInt(990)},
	})
	// 990 of C is gone: B>C restarts at invert(990) = 495, so 100 more input
	// yields f(595)-f(495) = 1171-990 = 181.
	require.Equal(t, "181", quoteBC(sim))
}

// invert must never map an output to a smaller input than interpolate needs: a
// round-down would let a later leg start earlier on the curve than the earlier legs left it.
func TestInvertRoundsAgainstTrader(t *testing.T) {
	// The second ladder has a positive backward intercept (300), so below the first
	// sample the proportional line binds instead of the extension.
	for _, ladder := range [][]Point{pts(500, 1000, 1000, 1900, 2000, 3000), pts(1000, 900, 2000, 1500)} {
		for _, y := range []uint64{1, 100, 400, 899, 900, 999, 1000, 1001, 1500, 1900, 2500, 2999} {
			if y > ladder[len(ladder)-1].Out.Uint64() {
				continue
			}
			var x, back uint256.Int
			invert(ladder, uint256.NewInt(y), &x)
			require.NoError(t, interpolate(ladder, &x, &back))
			require.GreaterOrEqual(t, back.Uint64(), y, "y=%d x=%d", y, x.Uint64())
		}
	}
	var x uint256.Int
	invert(pts(500, 1000, 1000, 1900, 2000, 3000), uint256.NewInt(3000), &x)
	require.Equal(t, uint64(2000), x.Uint64(), "at or above the last sample returns the last input")
}

// Extra is stored per pool in redis and ladders dominate its size, so the wire
// shape is pinned: short keys, ladders[from][to] as bare [in, out] string pairs.
func TestExtraWireShape(t *testing.T) {
	raw, err := json.Marshal(Extra{
		Flags: []uint16{SwapEnabledBit, SwapEnabledBit}, GateOK: true,
		Ladders: [][]Ladder{{{}, newLadder(pts(1000, 990, 2000, 1900))}, {{}, {}}},
	})
	require.NoError(t, err)
	require.JSONEq(t, `{"f":[2,2],"k":true,"l":[[[],[["1000","990"],["2000","1900"]]],[[],[]]]}`, string(raw))
	var back Extra
	require.NoError(t, json.Unmarshal(raw, &back))
	require.Equal(t, pts(1000, 990, 2000, 1900), back.ladder(0, 1))
	require.Empty(t, back.ladder(1, 0))
}

// An Extra written before the compact format (keys "flags"/"ladders") must not
// quote: it fails closed until the next track rewrites it (every 2-5s).
func TestOldExtraFailsClosed(t *testing.T) {
	old := `{"flags":[16,16],"gateOK":true,"ladders":[{"from":0,"to":1,"points":[{"in":"1000","out":"990"}]}]}`
	_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Address: CreditPoolCore, Exchange: DexType, Type: DexType, Extra: old,
		Tokens:   []*entity.PoolToken{{Address: usdc}, {Address: wmon}},
		Reserves: entity.PoolReserves{"1", "1"},
	}})
	require.ErrorIs(t, err, ErrBTRBadState)
}

// Gas follows the route length: a direct edge costs DefaultGas, each extra node the pool crosses
// (spoke to spoke) adds GasPerExtraHop; an Extra without hop data keeps DefaultGas.
func TestGasByRouteLength(t *testing.T) {
	var e Extra
	require.Equal(t, int64(DefaultGas), e.gas(0, 1))
	e.setHops(3, 0, 1, 2)
	e.setHops(3, 0, 2, 3)
	e.setHops(3, 2, 1, 4)
	require.Equal(t, int64(DefaultGas), e.gas(0, 1))
	require.Equal(t, int64(DefaultGas+GasPerExtraHop), e.gas(0, 2))
	require.Equal(t, int64(DefaultGas+2*GasPerExtraHop), e.gas(2, 1))
	require.Equal(t, int64(DefaultGas), e.gas(1, 0), "unrecorded pair")
	require.Equal(t, int64(DefaultGas), e.gas(-1, 9))

	raw, err := json.Marshal(Extra{Flags: []uint16{SwapEnabledBit, SwapEnabledBit}, SwapsOpen: true, Hops: [][]uint8{{0, 3}, {0, 0}},
		Ladders: [][]Ladder{{{}, newLadder(pts(1000, 900, 2000, 1700))}, {{}, {}}}})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Address: CreditPoolCore, Exchange: DexType, Type: DexType, Extra: string(raw),
		Tokens:   []*entity.PoolToken{{Address: usdc, Swappable: true, Decimals: 6}, {Address: wmon, Swappable: true, Decimals: 18}},
		Reserves: entity.PoolReserves{"1000000", "1000000"},
	}})
	require.NoError(t, err)
	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usdc, Amount: big.NewInt(1500)}, TokenOut: wmon,
	})
	require.NoError(t, err)
	require.Equal(t, int64(DefaultGas+GasPerExtraHop), res.Gas)
}

// A halted or swap-disabled leg has no route: its stored ladders are dropped, so it is offered
// to no partner and a quote through it is refused.
func TestHaltedLegNoRoute(t *testing.T) {
	sim := newSimExtra(t, Extra{Flags: []uint16{liveCoreFlags, 143}, SwapsOpen: true,
		Ladders: [][]Ladder{{{}, newLadder(pts(1000, 999))}, {newLadder(pts(1000, 999)), {}}}})
	require.Empty(t, sim.CanSwapTo(usdc))
	require.Empty(t, sim.CanSwapFrom(usdc))
	require.Empty(t, sim.CanSwapTo(wmon))
	_, err := calc(sim, 100)
	require.Equal(t, ErrBTRGated, err)
	require.True(t, sim.GetMetaInfo("", "").(PoolMeta).Gated)

	open := newSimExtra(t, Extra{Flags: []uint16{liveCoreFlags, 142}, SwapsOpen: true,
		Ladders: [][]Ladder{{{}, newLadder(pts(1000, 999))}, {newLadder(pts(1000, 999)), {}}}})
	require.Equal(t, []string{wmon}, open.CanSwapTo(usdc))
	require.Equal(t, []string{usdc}, open.CanSwapTo(wmon))
	require.False(t, open.GetMetaInfo("", "").(PoolMeta).Gated)
}

// Only tokens with a sampled ladder are offered as swap partners, in each direction.
func TestCanSwapOnlyLadderPairs(t *testing.T) {
	sim := newSim(t, SwapEnabledBit, pts(1000, 900, 2000, 1700)) // USDC -> WMON only
	require.Equal(t, []string{wmon}, sim.CanSwapTo(usdc))
	require.Empty(t, sim.CanSwapTo(wmon))
	require.Equal(t, []string{usdc}, sim.CanSwapFrom(wmon))
	require.Empty(t, sim.CanSwapFrom(usdc))
	require.Nil(t, sim.CanSwapTo("0xdead"))
}

// A zero reserve on the output token (the tracker's mark for a closed output leg) refuses the
// swap while the ladder is still stored; the same ladder quotes with a live reserve.
func TestCalcAmountOutZeroOutputReserve(t *testing.T) {
	sim := newSim(t, SwapEnabledBit, pts(1000, 999))
	_, err := calc(sim, 100)
	require.NoError(t, err)
	sim.Info.Reserves[1] = new(big.Int)
	require.NotNil(t, sim.ladders[1], "ladder kept")
	_, err = calc(sim, 100)
	require.Equal(t, ErrBTRGated, err)
}

// newAgedSim is newSim with quote-time haircut inputs: a WETH-like USDC -> spoke ladder sampled at
// block time 1000 with a fresh spoke mark, the USDC leg exempt. staleCheck is route finding.
func newAgedSim(t *testing.T, staleCheck bool, cuts [][]PairCut) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(Extra{
		Flags:     []uint16{SwapEnabledBit, SwapEnabledBit},
		SwapsOpen: true,
		Ladders:   [][]Ladder{{{}, newLadder(pts(1_000_000, 990_000, 2_000_000, 1_900_000))}, {{}, {}}},
		Time:      1000,
		Stale:     []StaleLeg{{Obs: 1000, Grace: 3}, {Obs: 1000, Sigma: 4608, Grace: 3}},
		Cuts:      cuts,
	})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Address: CreditPoolCore, Exchange: DexType, Type: DexType, Extra: string(extra),
		Tokens:   []*entity.PoolToken{{Address: usdc, Swappable: true, Decimals: 6}, {Address: wmon, Swappable: true, Decimals: 18}},
		Reserves: entity.PoolReserves{"10000000", "10000000"},
	}, Opts: pool.FactoryOpts{StaleCheck: staleCheck}})
	require.NoError(t, err)
	return sim
}

// atClock runs f with the quote clock at unix time now.
func atClock(t *testing.T, now uint64, f func()) {
	t.Helper()
	prev := nowUnix
	nowUnix = func() uint64 { return now }
	defer func() { nowUnix = prev }()
	f()
}

// The haircut is sized at quote time from the ladder's age plus InclusionAllowance, and a quote
// past MaxAge is dropped. Indexing (no stale check) prices at the sample time.
func TestCalcAmountOutHaircutByQuoteAge(t *testing.T) {
	const den = 2*pbps - 3000
	cuts := [][]PairCut{{{}, {Legs: []uint16{0, 1}, Den: den}}, {{}, {}}}
	want := func(isqrt uint64) string {
		d := 472*4608*isqrt/10_000 + 1
		return new(big.Int).Div(big.NewInt(int64(990_000*(den-d))), big.NewInt(den)).String()
	}
	quote := func(sim *PoolSimulator, now uint64) (out *big.Int, err error) {
		atClock(t, now, func() { out, err = calc(sim, 1_000_000) })
		return
	}
	sim := newAgedSim(t, true, cuts)
	for _, c := range []struct {
		now   uint64
		isqrt uint64
	}{{1000, 2}, {999, 2}, {1003, 3}, {1010, 4}} {
		out, err := quote(sim, c.now)
		require.NoError(t, err)
		require.Equal(t, want(c.isqrt), out.String(), "now=%d", c.now)
	}
	_, err := quote(sim, 1000+uint64(MaxAge/time.Second)+1)
	require.Equal(t, ErrBTRStale, err, "past MaxAge")

	out, err := quote(newAgedSim(t, false, cuts), 5000)
	require.NoError(t, err)
	require.Equal(t, want(2), out.String(), "indexing prices at the sample time")

	_, err = quote(newAgedSim(t, true, nil), 1000)
	require.Equal(t, ErrBTRNoRoute, err, "a sampled ladder without haircut inputs is not quoted")
}

// Split swaps along one pair still add up to at most the whole swap under the haircut.
func TestUpdateBalanceContinuesCurveUnderHaircut(t *testing.T) {
	sim := newAgedSim(t, true, [][]PairCut{{{}, {Legs: []uint16{0, 1}, Den: 2*pbps - 3000}}, {{}, {}}})
	atClock(t, 1004, func() {
		first, err := calc(sim, 1_000_000)
		require.NoError(t, err)
		whole, err := calc(sim, 2_000_000)
		require.NoError(t, err)
		cloned := sim.CloneState().(*PoolSimulator)
		cloned.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: usdc, Amount: big.NewInt(1_000_000)},
			TokenAmountOut: pool.TokenAmount{Token: wmon, Amount: first},
		})
		second, err := calc(cloned, 1_000_000)
		require.NoError(t, err)
		sum := new(big.Int).Add(first, second)
		require.LessOrEqual(t, sum.Cmp(whole), 0)
		require.LessOrEqual(t, new(big.Int).Sub(whole, sum).Int64(), int64(1), "rounding only")
	})
}

func BenchmarkCalcAmountOut(b *testing.B) {
	extra, _ := json.Marshal(Extra{
		Flags:     []uint16{SwapEnabledBit, SwapEnabledBit},
		SwapsOpen: true,
		Ladders:   [][]Ladder{{{}, newLadder(pts(1_000_000, 990_000, 2_000_000, 1_900_000))}, {{}, {}}},
		Time:      1000,
		Stale:     []StaleLeg{{Obs: 1000, Grace: 3}, {Obs: 1000, Sigma: 4608, Grace: 3}},
		Cuts:      [][]PairCut{{{}, {Legs: []uint16{0, 1}, Den: 2*pbps - 3000}}, {{}, {}}},
	})
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Address: CreditPoolCore, Exchange: DexType, Type: DexType, Extra: string(extra),
		Tokens:   []*entity.PoolToken{{Address: usdc, Swappable: true, Decimals: 6}, {Address: wmon, Swappable: true, Decimals: 18}},
		Reserves: entity.PoolReserves{"10000000", "10000000"},
	}, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(b, err)
	nowUnix = func() uint64 { return 1004 }
	b.Cleanup(func() { nowUnix = func() uint64 { return uint64(time.Now().Unix()) } })
	params := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: usdc, Amount: big.NewInt(1_500_000)}, TokenOut: wmon}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := sim.CalcAmountOut(params); err != nil {
			b.Fatal(err)
		}
	}
}

// v15 buy-leg impact floor: the quote applies the floor's worst case at g10 max for the leg's
// size (u = vol*Q/max(R,L)), never raising the sampled output.
func TestV15ImpactFloorBuyHaircut(t *testing.T) {
	// USDC -> WMON buy leg: amountIn 1e6 (USDC, 6 decimals), out 5e8 (WMON, 18 decimals).
	// MidSell(base) = 1e18 and MidBuy(WMON) = 2e27 put the contract's buy volume at ~5e8.
	book := uint256.NewInt(1_000_000_000)
	midBuy := uint256.MustFromDecimal("2000000000000000000000000000")
	e := Extra{
		Version: 15, Base: usdc,
		Floors: []FloorLeg{{MidSell: uint256.NewInt(1_000_000_000_000_000_000)},
			{A: 1000, Lam: 40, Cap: 5, Dz: 20000, M0: 0, Book: book, FloorAt: 1000, MidBuy: midBuy}},
		Flags: []uint16{liveCoreFlags, 142}, SwapsOpen: true,
		Ladders: [][]Ladder{{{}, newLadder(pts(1_000_000, 500_000_000))}, {{}, {}}},
		Time:    1000,
		Cuts:    [][]PairCut{{{}, {Den: 2 * pbps}}, {{}, {}}},
	}
	sim := newSimExtra(t, e)
	out, err := calc(sim, 1_000_000)
	require.NoError(t, err)
	vol := sim.buyVolume(0, 1, uint256.NewInt(1_000_000))
	require.NotNil(t, vol)
	var u uint256.Int
	u.Mul(vol, uint256.NewInt(impactQ))
	u.Div(&u, book)
	require.Less(t, u.Uint64(), uint64(impactQ))
	// g10 = 10 + 40*min(9,5) = 210; c = F(u - DZ).
	dz := uint256.NewInt(20000)
	c := ifF(&u, dz)
	require.False(t, c.IsZero())
	var num, den uint256.Int
	num.Mul(&c, uint256.NewInt(1000*210))
	den.Mul(&u, uint256.MustFromDecimal("1000000000000000000000000"))
	// factor 1/(1+a) = den/(den+num), then the spread's 1 pbps rounding allowance.
	var summed, want, spread uint256.Int
	summed.Add(&den, &num)
	want.MulDivOverflow(uint256.NewInt(500_000_000), &den, &summed)
	spread.MulDivOverflow(&want, uint256.NewInt(2*pbps-1), uint256.NewInt(2*pbps))
	require.Equal(t, spread.Dec(), out.String())
	require.Negative(t, out.Cmp(big.NewInt(500_000_000)))
}

// v15 sell-leg impact floor: the quote applies the floor's worst case over the smallest sampled
// sell price / mark (Px), never raising the sampled output.
func TestV15ImpactFloorSellHaircut(t *testing.T) {
	book := uint256.NewInt(2_000_000)
	e := Extra{
		Version: 15, Base: usdc,
		Floors: []FloorLeg{{}, {A: 1000, Lam: 40, Cap: 5, Dz: 20000, M0: 0, Book: book, FloorAt: 1000}},
		Flags:  []uint16{liveCoreFlags, 142}, SwapsOpen: true,
		Ladders: [][]Ladder{{{}, {}}, {newLadder(pts(1_000_000, 500_000_000)), {}}},
		Time:    1000,
		Cuts:    [][]PairCut{{{}, {}}, {{Den: 2 * pbps, Px: 900_000}, {}}},
	}
	sim := newSimExtra(t, e)
	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: wmon, Amount: big.NewInt(1_000_000)}, TokenOut: usdc,
	})
	require.NoError(t, err)
	// vol = 1e6, book 2e6 => u = 5e5 (50% of book); g10 = 210.
	var u uint256.Int
	u.Mul(uint256.NewInt(1_000_000), uint256.NewInt(impactQ))
	u.Div(&u, book)
	require.Equal(t, uint64(500_000), u.Uint64())
	dz := uint256.NewInt(20000)
	c := ifF(&u, dz)
	var an, ad uint256.Int
	an.Mul(&c, uint256.NewInt(1000*210))
	ad.Mul(&u, uint256.MustFromDecimal("1000000000000000000000000"))
	var r, anScaled, fnum, fden uint256.Int
	r.SetUint64(900_000)
	anScaled.Mul(&an, uint256.NewInt(1_000_000))
	fnum.Mul(&r, &ad)
	fden.Set(&fnum)
	fnum.Sub(&fnum, &anScaled)
	var want, spread uint256.Int
	want.MulDivOverflow(uint256.NewInt(500_000_000), &fnum, &fden)
	spread.MulDivOverflow(&want, uint256.NewInt(2*pbps-1), uint256.NewInt(2*pbps))
	require.Equal(t, spread.Dec(), res.TokenAmountOut.Amount.String())
	require.Negative(t, res.TokenAmountOut.Amount.Cmp(big.NewInt(500_000_000)))
}

// A second swap through a leg pays for the first one: the floor on top of the carried size, and
// the follow-on toll the first one armed. Without both the route's second chunk over-quotes.
func TestV15RouteSecondSwapPaysCarryAndToll(t *testing.T) {
	sim := func(kb uint8) *PoolSimulator {
		return newSimExtra(t, Extra{
			Version: 15, Base: usdc,
			Floors: []FloorLeg{{}, {A: 1000, Lam: 40, Cap: 5, Dz: 20000, Kb: kb, Ud: 25,
				Book: uint256.NewInt(10_000_000), FloorAt: 1000}},
			Flags: []uint16{liveCoreFlags, 142}, SwapsOpen: true,
			Ladders: [][]Ladder{{{}, {}}, {newLadder(pts(1_000_000, 500_000_000, 2_000_000, 1_000_000_000)), {}}},
			Time:    1000,
			Cuts:    [][]PairCut{{{}, {}}, {{Den: 2*pbps - 2000, Px: 1_000_000}, {}}},
		})
	}
	params := pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: wmon, Amount: big.NewInt(1_000_000)}, TokenOut: usdc,
	}
	second := func(kb uint8) (first, next int64) {
		s := sim(kb)
		r, err := s.CalcAmountOut(params)
		require.NoError(t, err)
		s.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: params.TokenAmountIn, TokenAmountOut: *r.TokenAmountOut})
		r2, err := s.CalcAmountOut(params)
		require.NoError(t, err)
		return r.TokenAmountOut.Amount.Int64(), r2.TokenAmountOut.Amount.Int64()
	}
	first, floorOnly := second(0)
	require.Less(t, floorOnly, first, "floor on the carried size, the ladder being linear")
	tolledFirst, tolled := second(60)
	require.Equal(t, first, tolledFirst, "no toll before this route armed the leg")
	// toll = spread(2000)*kb/20e6 * (1 + min(m, 3ud)/ud), m = 10% of book, ud = 2.5%: 4x60bps.
	require.InEpsilon(t, 240e-4, float64(floorOnly-tolled)/500_000_000, 0.01)
}

// A spoke-to-spoke route chains both legs' ratios: with both already used, the product must not
// wrap 256 bits (a wrapped factor quotes more than the first swap).
func TestV15RouteSecondSwapBothLegsArmed(t *testing.T) {
	leg := FloorLeg{A: 1000, Lam: 40, Cap: 5, Dz: 20000, Kb: 80, Ud: 25,
		Book: uint256.NewInt(10_000_000), FloorAt: 1000,
		MidSell: uint256.NewInt(1e18), MidBuy: uint256.MustFromDecimal("1000000000000000000")}
	sim := newSimExtra(t, Extra{
		Version: 15, Floors: []FloorLeg{leg, leg}, Flags: []uint16{142, 142}, SwapsOpen: true,
		Ladders: [][]Ladder{{{}, newLadder(pts(1_000_000, 1_000_000, 2_000_000, 2_000_000))}, {{}, {}}},
		Time:    1000,
		Cuts:    [][]PairCut{{{}, {Den: 2*pbps - 2000, Px: 1_000_000}}, {{}, {}}},
	})
	first, err := calc(sim, 1_000_000)
	require.NoError(t, err)
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: usdc, Amount: big.NewInt(1_000_000)},
		TokenAmountOut: pool.TokenAmount{Token: wmon, Amount: first},
	})
	second, err := calc(sim, 1_000_000)
	require.NoError(t, err)
	require.Less(t, second.Int64(), first.Int64())
	require.Greater(t, second.Int64(), first.Int64()*8/10)
}
