package efficientprop

import (
	"cmp"
	"math/big"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func calcIn(sim *PoolSimulator, tokenIn, tokenOut string, amountOut *big.Int, limit pool.SwapLimitBig) (
	*pool.CalcAmountInResult, error) {
	return sim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: tokenOut, Amount: amountOut},
		TokenIn:        tokenIn,
		Limit:          limit,
	})
}

// requirePartialLeavesRoom requires res, a partial fill of want selling WETH where top is the most the side takes, to
// ask 100 parts per million under top and no less: a leg planned at it still fills where its share of the route is
// rounded up by nearly that much.
func requirePartialLeavesRoom(t *testing.T, sim *PoolSimulator, res *pool.CalcAmountInResult, want, top *big.Int,
	limit pool.SwapLimitBig) {
	t.Helper()
	in := res.TokenAmountIn.Amount
	ppm := func(n int64) *big.Int {
		return new(big.Int).Div(new(big.Int).Mul(top, big.NewInt(n)), big.NewInt(1_000_000))
	}
	require.LessOrEqual(t, in.Cmp(ppm(999_900)), 0, "%s leaves no margin under %s", in, top)
	require.GreaterOrEqual(t, in.Cmp(ppm(999_899)), 0, "%s leaves more than the margin under %s", in, top)

	fwd, err := calc(sim, simWETH, simUSDC, in, limit)
	require.NoError(t, err)
	require.NotNil(t, res.RemainingTokenAmountOut)
	assert.Equal(t, new(big.Int).Sub(want, fwd.TokenAmountOut.Amount), res.RemainingTokenAmountOut.Amount)

	_, err = calc(sim, simWETH, simUSDC, roundedUp(in), limit)
	require.NoError(t, err, "a leg of %s rounded up", in)
}

// roundedUp is a leg planned at amount that arrives just under 100 parts per million larger.
func roundedUp(amount *big.Int) *big.Int {
	return new(big.Int).Add(amount, new(big.Int).Div(amount, big.NewInt(10_001)))
}

// TestCalcAmountInIsTheLeastThatPays holds the inverse to a search of every input, on small ladders of up to two runs
// whose custody or limit can end inside a span: the least input that pays, else the least that pays as much as the margin
// leaves.
func TestCalcAmountInIsTheLeastThatPays(t *testing.T) {
	test.SkipCI(t) // twelve seconds under -race
	rnd := rand.New(rand.NewSource(1))
	var whole, partial, none int
	for range 600 {
		points := make([]Point, 1+rnd.Intn(6))
		var top, most int
		for k := range points {
			top, most = top+2+rnd.Intn(4000), most+1+rnd.Intn(4000)
			points[k] = pt(int64(top), int64(most))
		}
		sim := mustSim(t, [2][]Point{points, nil})
		var err error
		sim.curves[0], err = newStepCurve(points, rnd.Intn(len(points)+1), nil, nil)
		require.NoError(t, err)
		sim.custody[1].SetUint64(uint64(1 + rnd.Intn(most*3/2)))
		inv := inverse{s: sim, c: &sim.curves[0], in: 0}
		if rnd.Intn(2) == 0 {
			inv.room = uint256.NewInt(uint64(1 + rnd.Intn(most*3/2)))
		}

		paid := make([]uint64, top+2) // by input, 0 where it is refused
		var runs [][2]int             // the first and the last input of each run that is paid
		for x := 1; x <= top; x++ {
			f, err := sim.fill(0, uint256.NewInt(uint64(x)), inv.room)
			if err != nil {
				continue
			}
			if paid[x] = f.out.Uint64(); paid[x-1] == 0 {
				runs = append(runs, [2]int{x, x})
			}
			runs[len(runs)-1][1] = x
		}
		slices.SortStableFunc(runs, func(a, b [2]int) int { return cmp.Compare(paid[b[1]], paid[a[1]]) })
		for range 30 {
			want := uint64(1 + rnd.Intn(most*5/4))
			least := slices.IndexFunc(paid, func(out uint64) bool { return out >= want })
			if least >= 0 {
				whole++
			}
			for _, run := range runs {
				if x := run[1] - (run[1]+partialFillMargin-1)/partialFillMargin; least < 0 && x >= run[0] {
					least = run[0] + slices.IndexFunc(paid[run[0]:], func(out uint64) bool { return out >= paid[x] })
					partial++
				}
			}
			f, err := inv.least(uint256.NewInt(want))
			if least < 0 {
				none++
				require.Error(t, err)
				continue
			}
			require.NoError(t, err)
			require.Equal(t, uint64(least), f.in.Uint64(), "%v from %d, %d of it held: the input that pays %d", points,
				sim.curves[0].from, &sim.custody[1], want)
			require.Equal(t, paid[least], f.out.Uint64())
		}
	}
	assert.Greater(t, whole, 5000)
	assert.Greater(t, partial, 2000)
	assert.Positive(t, none)
}

func TestCanCalcAmountInRegistered(t *testing.T) {
	_, ok := pool.CanCalcAmountIn[DexType]
	assert.True(t, ok, "registering PoolSimulator exposes efficient-prop in pool.CanCalcAmountIn")
}

// TestCanSwapDirectionsListsOnlyQuotableSides verifies CanSwapFrom and CanSwapTo omit dark,
// empty, custody-starved, and already-filled directions so testutil.TestCalcAmountIn and the
// router never ask an unquotable side.
func TestCanSwapDirectionsListsOnlyQuotableSides(t *testing.T) {
	// One-sided listing: only token0 -> token1 has a ladder.
	oneSided := mustSim(t, [2][]Point{simLadders()[0], nil})
	assert.Equal(t, []string{simUSDC}, oneSided.CanSwapFrom(simWETH))
	assert.Nil(t, oneSided.CanSwapFrom(simUSDC))
	assert.Equal(t, []string{simWETH}, oneSided.CanSwapTo(simUSDC))
	assert.Nil(t, oneSided.CanSwapTo(simWETH))
	assert.Nil(t, oneSided.CanSwapFrom("0x9999999999999999999999999999999999999999"))
	assert.Nil(t, oneSided.CanSwapTo("0x9999999999999999999999999999999999999999"))

	// testutil.TestCalcAmountIn must pass cleanly on a one-sided listing.
	testutil.TestCalcAmountIn(t, oneSided, 16)

	// Empty listing: neither side is quotable.
	empty := mustSim(t, [2][]Point{})
	assert.Nil(t, empty.CanSwapFrom(simWETH))
	assert.Nil(t, empty.CanSwapFrom(simUSDC))
	assert.Nil(t, empty.CanSwapTo(simWETH))
	assert.Nil(t, empty.CanSwapTo(simUSDC))

	// After filling token0 -> token1, that direction is no longer listed while token1 -> token0 stays.
	both := mustSim(t, simLadders())
	res, err := calc(both, simWETH, simUSDC, big.NewInt(1e18), nil)
	require.NoError(t, err)
	both.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e18)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	assert.Nil(t, both.CanSwapFrom(simWETH))
	assert.Nil(t, both.CanSwapTo(simUSDC))
	assert.Equal(t, []string{simWETH}, both.CanSwapFrom(simUSDC))
	assert.Equal(t, []string{simUSDC}, both.CanSwapTo(simWETH))

	// Custody below first point makes a non-credit direction unquotable.
	p := simPool(t, simLadders(), time.Now().Unix())
	p.Reserves = entity.PoolReserves{"100000000000000000000", "1000000"} // 1 USDC < 300 USDC first point
	low, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	assert.Nil(t, low.CanSwapFrom(simWETH))
	assert.Equal(t, []string{simWETH}, low.CanSwapFrom(simUSDC))
}

// TestCalcAmountInGatesMatchCalcAmountOut checks every gate CalcAmountOut enforces: invalid
// token, staleness (honouring StaleCheck), second fill, zero/nil output, empty ladder, custody,
// and shared swap limits.
func TestCalcAmountInGatesMatchCalcAmountOut(t *testing.T) {
	sim := mustSim(t, simLadders())

	_, err := calcIn(sim, simWETH, "0x9999999999999999999999999999999999999999", big.NewInt(1e6), nil)
	assert.ErrorIs(t, err, ladder.ErrInvalidToken)
	_, err = calcIn(sim, simWETH, simWETH, big.NewInt(1e6), nil)
	assert.ErrorIs(t, err, ladder.ErrInvalidToken)
	_, err = calcIn(sim, simWETH, simUSDC, nil, nil)
	assert.ErrorIs(t, err, ladder.ErrNoQuote)
	_, err = calcIn(sim, simWETH, simUSDC, big.NewInt(0), nil)
	assert.ErrorIs(t, err, ladder.ErrNoQuote)
	_, err = calcIn(sim, simWETH, simUSDC, big.NewInt(-1), nil)
	assert.ErrorIs(t, err, ladder.ErrNoQuote)

	// Empty direction -> ErrNoQuote.
	oneSided := mustSim(t, [2][]Point{simLadders()[0], nil})
	_, err = calcIn(oneSided, simUSDC, simWETH, big.NewInt(1e15), nil)
	assert.ErrorIs(t, err, ladder.ErrNoQuote)

	// Stale gate: honoured when StaleCheck is on, skipped when StaleCheck is off.
	now := time.Now().Unix()
	stale := mustSim(t, simLadders())
	stale.validUntil = uint64(now) - 1
	_, err = calcIn(stale, simWETH, simUSDC, big.NewInt(300e6), nil)
	assert.ErrorIs(t, err, ladder.ErrStale)

	noStale := newFixtureSim(t, false)
	_, err = calcIn(noStale, noStale.Info.Tokens[0], noStale.Info.Tokens[1], bi("312468744624537600"), nil)
	require.NoError(t, err)

	// Second fill in the same direction -> ErrSecondFill.
	cloned := sim.CloneState().(*PoolSimulator)
	res, err := calc(cloned, simWETH, simUSDC, big.NewInt(1e18), nil)
	require.NoError(t, err)
	cloned.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e18)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	_, err = calcIn(cloned, simWETH, simUSDC, big.NewInt(300e6), nil)
	assert.ErrorIs(t, err, ErrSecondFill)
	// Opposite direction remains quotable on a non-credit listing.
	_, err = calcIn(cloned, simUSDC, simWETH, bi("99900099900099900"), nil)
	assert.NoError(t, err)

	// Custody that doesn't pay the smallest size -> its own refusal, not ErrNoQuote.
	poor := simPool(t, simLadders(), time.Now().Unix())
	poor.Reserves = entity.PoolReserves{"100000000000000000000", "1000000"}
	sim, err = NewPoolSimulator(pool.FactoryParams{EntityPool: poor})
	require.NoError(t, err)
	_, err = calcIn(sim, simWETH, simUSDC, big.NewInt(300e6), nil)
	assert.ErrorIs(t, err, ladder.ErrInsufficientLiquidity)
}

// TestCalcAmountInExactPointsChordsPartialsAndPlateaus checks exact points, below-first-point,
// flat (!chord) spans, custody caps, partial fills with RemainingTokenAmountOut, plateaus,
// gas (including gasFirstOfInput), and purity.
func TestCalcAmountInExactPointsChordsPartialsAndPlateaus(t *testing.T) {
	sim := mustSim(t, simLadders())

	// Below first point -> returns x[0], no remaining.
	res, err := calcIn(sim, simWETH, simUSDC, big.NewInt(1), nil)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(1e17), res.TokenAmountIn.Amount)
	assert.Nil(t, res.RemainingTokenAmountOut)
	assert.Equal(t, simGas[0], res.Gas)

	// Exact sampled point -> exact input.
	res, err = calcIn(sim, simWETH, simUSDC, big.NewInt(3000e6), nil)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(1e18), res.TokenAmountIn.Amount)
	assert.Nil(t, res.RemainingTokenAmountOut)

	// Interior chord midpoint: 4498500000 USDC -> 1.5 WETH and the 16 input units the chord is shifted by, so the
	// inverse never asks less than the exact-in quote needs.
	res, err = calcIn(sim, simWETH, simUSDC, big.NewInt(4498500000), nil)
	require.NoError(t, err)
	assert.Equal(t, bi("1500000000000000016"), res.TokenAmountIn.Amount)
	assert.Nil(t, res.RemainingTokenAmountOut)

	// Past top of ladder (8991e6 for 3e18) -> partial fill a margin under the top.
	res, err = calcIn(sim, simWETH, simUSDC, big.NewInt(10000e6), nil)
	require.NoError(t, err)
	requirePartialLeavesRoom(t, sim, res, big.NewInt(10000e6), big.NewInt(3e18), nil)

	// Huge amountOut (> 2^256) -> still partial fill cleanly without overflow.
	huge := new(big.Int).Lsh(big.NewInt(1), 260)
	res, err = calcIn(sim, simWETH, simUSDC, huge, nil)
	require.NoError(t, err)
	requirePartialLeavesRoom(t, sim, res, huge, big.NewInt(3e18), nil)

	// All of the top's output, and no more, is no partial fill: the top itself.
	res, err = calcIn(sim, simWETH, simUSDC, big.NewInt(8991e6), nil)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(3e18), res.TokenAmountIn.Amount)
	assert.Nil(t, res.RemainingTokenAmountOut)

	// A side sampled at one size has none the margin leaves: it pays that size's output, and no part of a larger one.
	oneSize := mustSim(t, [2][]Point{{pt(1e18, 3000e6)}, nil})
	res, err = calcIn(oneSize, simWETH, simUSDC, big.NewInt(3000e6), nil)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(1e18), res.TokenAmountIn.Amount)
	_, err = calcIn(oneSize, simWETH, simUSDC, big.NewInt(5000e6), nil)
	assert.ErrorIs(t, err, ladder.ErrNoQuote)

	// Convex/flat spans (!chord): must jump to x[k] since x[k]-1 only pays y[k-1].
	convex := mustSim(t, [2][]Point{{pt(100, 100), pt(200, 190), pt(300, 300), pt(400, 390)}, nil})
	require.False(t, convex.curves[0].chord[1])
	require.False(t, convex.curves[0].chord[2])
	res, err = calcIn(convex, simWETH, simUSDC, big.NewInt(101), nil)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(200), res.TokenAmountIn.Amount, "flat span jumps to x[1]")
	res, err = calcIn(convex, simWETH, simUSDC, big.NewInt(191), nil)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(300), res.TokenAmountIn.Amount, "flat span jumps to x[2]")
	testutil.TestCalcAmountIn(t, convex, 16)

	// Plateau at top: minimal input is the first point achieving the plateau, not the end.
	plateau := mustSim(t, [2][]Point{{pt(1000, 1000), pt(2000, 1900), pt(3000, 1900)}, nil})
	res, err = calcIn(plateau, simWETH, simUSDC, big.NewInt(1900), nil)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(2000), res.TokenAmountIn.Amount, "plateau returns first minimal input")
	res, err = calcIn(plateau, simWETH, simUSDC, big.NewInt(2500), nil)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(2000), res.TokenAmountIn.Amount, "partial past plateau returns first minimal input")
	require.NotNil(t, res.RemainingTokenAmountOut)
	assert.Equal(t, big.NewInt(600), res.RemainingTokenAmountOut.Amount)

	// Custody cap strictly inside a span: 4000e6 USDC custody caps between 1e18 (3000e6) and 2e18 (5997e6).
	p := simPool(t, simLadders(), time.Now().Unix())
	p.Reserves = entity.PoolReserves{"100000000000000000000", "4000000000"}
	capped, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	res, err = calcIn(capped, simWETH, simUSDC, big.NewInt(5000e6), nil)
	require.NoError(t, err)
	require.NotNil(t, res.RemainingTokenAmountOut)
	filled := new(big.Int).Sub(big.NewInt(5000e6), res.RemainingTokenAmountOut.Amount)
	fwd, err := calc(capped, simWETH, simUSDC, res.TokenAmountIn.Amount, nil)
	require.NoError(t, err)
	assert.Equal(t, filled, fwd.TokenAmountOut.Amount)
	assert.LessOrEqual(t, filled.Cmp(big.NewInt(4000e6)), 0)
	_, err = calc(capped, simWETH, simUSDC, roundedUp(res.TokenAmountIn.Amount), nil)
	require.NoError(t, err, "a leg rounded up stays within the custody")
	// Asking for filled again leaves no remaining.
	res2, err := calcIn(capped, simWETH, simUSDC, filled, nil)
	require.NoError(t, err)
	assert.Nil(t, res2.RemainingTokenAmountOut)
	assert.Equal(t, res.TokenAmountIn.Amount, res2.TokenAmountIn.Amount)
	testutil.TestCalcAmountIn(t, capped, 16)
}

// TestCalcAmountInCreditListingAndSharedLimit tests mixed custody + routed credit listings:
// crossing ErrCreditStep jumps to x[from] with routed Gas/SwapInfo, and depleted custody falls through to routed fills.
func TestCalcAmountInCreditListingAndSharedLimit(t *testing.T) {
	limitGas := [2]int64{1_400_000, 0}
	p := creditPool(t, 2, func(e *Extra) { e.Credit.Limit = &limitGas })
	p.Reserves = entity.PoolReserves{"100000000000000000000", "7000000000"}
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)

	// Inside custody (1500e6 USDC): custody gas, Routed=false, the route's limit.
	res, err := calcIn(sim, simWETH, simUSDC, big.NewInt(1500e6), nil)
	require.NoError(t, err)
	assert.Equal(t, int64(171_000), res.Gas)
	assert.Equal(t, SwapInfo{GasLimit: 1_400_000}, res.SwapInfo)
	assert.Nil(t, res.RemainingTokenAmountOut)

	// Across ErrCreditStep (4000e6 USDC, between 3000e6 custody top and 5997e6 first routed):
	// jumps to x[2] = 2e18, routed gas and GasLimit.
	res, err = calcIn(sim, simWETH, simUSDC, big.NewInt(4000e6), nil)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(2e18), res.TokenAmountIn.Amount)
	assert.Equal(t, int64(610_501), res.Gas)
	assert.Equal(t, SwapInfo{Routed: true, GasLimit: 1_400_000}, res.SwapInfo)
	assert.Nil(t, res.RemainingTokenAmountOut)

	// Past custody reserve (8000e6 USDC > 7000e6 reserve): routed fills past custody.
	inv := sharedLimit(sim)
	res, err = calcIn(sim, simWETH, simUSDC, big.NewInt(8000e6), inv)
	require.NoError(t, err)
	assert.Nil(t, res.RemainingTokenAmountOut)
	assert.Equal(t, SwapInfo{Routed: true, GasLimit: 1_400_000}, res.SwapInfo)
	fwd, err := calc(sim, simWETH, simUSDC, res.TokenAmountIn.Amount, inv)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, fwd.TokenAmountOut.Amount.Cmp(big.NewInt(8000e6)), 0)

	// Past the routed top (8991e6 for 3e18): a routed partial fill, a margin under it.
	res, err = calcIn(sim, simWETH, simUSDC, big.NewInt(10000e6), inv)
	require.NoError(t, err)
	requirePartialLeavesRoom(t, sim, res, big.NewInt(10000e6), big.NewInt(3e18), inv)
	assert.Equal(t, SwapInfo{Routed: true, GasLimit: 1_400_000}, res.SwapInfo)

	// A route sampled at one size (3e18) quotes nothing under it: the partial fill is the custody's, whose top is 2e18.
	pOnce := creditPool(t, 3, nil)
	pOnce.Reserves = entity.PoolReserves{"100000000000000000000", "7000000000"}
	onceSim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: pOnce})
	require.NoError(t, err)
	onceInv := sharedLimit(onceSim)
	res, err = calcIn(onceSim, simWETH, simUSDC, big.NewInt(10000e6), onceInv)
	require.NoError(t, err)
	requirePartialLeavesRoom(t, onceSim, res, big.NewInt(10000e6), big.NewInt(2e18), onceInv)
	assert.Equal(t, SwapInfo{GasLimit: gasLimitMax}, res.SwapInfo)

	// Depleted custody (100e6 < 300e6 first point) falls through to routed x[2]=2e18.
	pLow := creditPool(t, 2, nil)
	pLow.Reserves = entity.PoolReserves{"100000000000000000000", "100000000"}
	lowSim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: pLow})
	require.NoError(t, err)
	res, err = calcIn(lowSim, simWETH, simUSDC, big.NewInt(200e6), sharedLimit(lowSim))
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(2e18), res.TokenAmountIn.Amount)
	assert.Equal(t, SwapInfo{Routed: true, GasLimit: gasLimitMax}, res.SwapInfo)

	// Full testutil round-trip on the mixed credit listing.
	testutil.TestCalcAmountIn(t, sim, 16)
}

// TestCalcAmountInNeverUnderAsksFrontLadder verifies against an exact port of PropAMMFront._ladder
// (with per-rung ceil input charging) that CalcAmountIn NEVER asks for less input than the front
// charges to deliver the requested output, and that CalcAmountOut(amountIn) >= filledOut while
// amountIn - 1 falls short or errors.
func TestCalcAmountInNeverUnderAsksFrontLadder(t *testing.T) {
	// Exact PropAMMFront._ladder port (PropAMMFront.sol:1686-1757) on the fill rig's parameters.
	ppm := big.NewInt(1_000_000)
	e36 := new(big.Int).Exp(big.NewInt(10), big.NewInt(36), nil)
	askScale := new(big.Int).Lsh(big.NewInt(1), 96)
	askNum := new(big.Int).Lsh(e36, 96)

	anchor := new(big.Int).Mul(bi("1249999978496"), new(big.Int).Exp(big.NewInt(10), big.NewInt(24), nil))
	frontQuote := func(bid bool, amountIn *big.Int) *big.Int {
		D := e36
		total, num, rungs, c, step := bi("1310720000000000000"), int64(40), 4, int64(100), int64(20)
		if !bid {
			D = askScale
			total, num, rungs, c, step = bi("1048576000000000000"), int64(20), 3, int64(125), int64(6)
		}
		pos := new(big.Int)
		bound := new(big.Int).Set(total)
		inp := new(big.Int).Set(amountIn)
		n := new(big.Int)
		d := c
		end := new(big.Int).Div(new(big.Int).Mul(total, big.NewInt(num)), big.NewInt(80))
		rung := new(big.Int).Div(new(big.Int).Sub(total, end), big.NewInt(int64(rungs)))
		for j := 0; ; j++ {
			if j == rungs {
				end = new(big.Int).Set(total)
			}
			if pos.Cmp(end) < 0 {
				part := new(big.Int).Sub(end, pos)
				if part.Cmp(bound) > 0 {
					part.Set(bound)
				}
				var q *big.Int
				if bid {
					q = new(big.Int).Div(new(big.Int).Mul(anchor, big.NewInt(1_000_000-d)), ppm)
				} else {
					den := big.NewInt(1_000_000 - d)
					pu := new(big.Int).Div(new(big.Int).Add(new(big.Int).Mul(anchor, ppm), new(big.Int).Sub(den, big.NewInt(1))), den)
					q = new(big.Int).Div(askNum, pu)
				}
				// need = ceil(part * D / q)
				numNeed := new(big.Int).Mul(part, D)
				need := new(big.Int).Div(new(big.Int).Add(numNeed, new(big.Int).Sub(q, big.NewInt(1))), q)
				if inp.Cmp(need) < 0 {
					n.Add(n, new(big.Int).Mul(inp, q))
					inp.SetInt64(0)
					break
				}
				n.Add(n, new(big.Int).Mul(part, D))
				inp.Sub(inp, need)
				bound.Sub(bound, part)
				pos.Add(pos, part)
				if inp.Sign() == 0 || bound.Sign() == 0 {
					break
				}
			}
			if j == rungs {
				break
			}
			end.Add(end, rung)
			d += step
		}
		if inp.Sign() != 0 {
			return nil // did not consume whole input
		}
		return new(big.Int).Div(n, D)
	}

	sim := newFixtureSim(t, false)
	rng := rand.New(rand.NewSource(42))
	one := big.NewInt(1)
	checked := 0
	for dir := range 2 {
		bid := dir == 0
		tokIn, tokOut := sim.Info.Tokens[dir], sim.Info.Tokens[1-dir]
		topOut := sim.curves[dir].y[len(sim.curves[dir].y)-1].ToBig()
		// Probe rung boundaries (-1, 0, +1) and 100 random targets across the entire ladder.
		targets := []*big.Int{big.NewInt(1)}
		for _, y := range sim.curves[dir].y {
			yb := y.ToBig()
			for _, delta := range []int64{-1, 0, 1} {
				v := new(big.Int).Add(yb, big.NewInt(delta))
				if v.Sign() > 0 {
					targets = append(targets, v)
				}
			}
		}
		for range 100 {
			targets = append(targets, new(big.Int).Add(new(big.Int).Rand(rng, topOut), one))
		}
		for _, target := range targets {
			resIn, err := calcIn(sim, tokIn, tokOut, target, nil)
			require.NoError(t, err)
			wantFilled := target
			if resIn.RemainingTokenAmountOut != nil && resIn.RemainingTokenAmountOut.Amount.Sign() > 0 {
				wantFilled = new(big.Int).Sub(target, resIn.RemainingTokenAmountOut.Amount)
			}
			inAmt := resIn.TokenAmountIn.Amount
			// 1. Exact-in simulator covers wantFilled, and inAmt - 1 falls short or errors.
			fwd, err := calc(sim, tokIn, tokOut, inAmt, nil)
			require.NoError(t, err)
			require.GreaterOrEqual(t, fwd.TokenAmountOut.Amount.Cmp(wantFilled), 0,
				"dir %d target %s: CalcAmountOut(%s)=%s < %s", dir, target, inAmt, fwd.TokenAmountOut.Amount, wantFilled)
			if less, err := calc(sim, tokIn, tokOut, new(big.Int).Sub(inAmt, one), nil); err == nil {
				require.Less(t, less.TokenAmountOut.Amount.Cmp(wantFilled), 0,
					"dir %d target %s: %s-1 already reaches %s", dir, target, inAmt, wantFilled)
			}
			// 2. Real PropAMMFront._ladder at inAmt delivers >= wantFilled (never under-asks front!).
			onChainOut := frontQuote(bid, inAmt)
			require.NotNil(t, onChainOut, "dir %d: front rejected amountIn %s", dir, inAmt)
			require.GreaterOrEqual(t, onChainOut.Cmp(wantFilled), 0,
				"dir %d target %s: front(%s)=%s < %s (under-asked front!)", dir, target, inAmt, onChainOut, wantFilled)
			checked++
		}
	}
	assert.Greater(t, checked, 200)
}

// Verify CalcAmountIn never mutates PoolSimulator state on success or failure.
func TestCalcAmountInIsPure(t *testing.T) {
	sim := newFixtureSim(t, false)
	before := *sim
	beforeRes := []*big.Int{new(big.Int).Set(sim.Info.Reserves[0]), new(big.Int).Set(sim.Info.Reserves[1])}

	_, err := calcIn(sim, sim.Info.Tokens[0], sim.Info.Tokens[1], bi("312468744624537600"), nil)
	require.NoError(t, err)
	_, err = calcIn(sim, sim.Info.Tokens[0], sim.Info.Tokens[1], big.NewInt(0), nil)
	require.Error(t, err)
	_, err = calcIn(sim, sim.Info.Tokens[0], "0x9999999999999999999999999999999999999999", big.NewInt(1), nil)
	require.Error(t, err)

	assert.Equal(t, before.filled, sim.filled)
	assert.Equal(t, before.custody, sim.custody)
	assert.Equal(t, beforeRes, sim.Info.Reserves)
}
