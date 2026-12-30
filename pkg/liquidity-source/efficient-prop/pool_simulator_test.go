package efficientprop

import (
	"bytes"
	"math/big"
	"math/rand"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/msgpack/v5"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

const (
	simDoor    = "0x5555555555555555555555555555555555555555"
	simFront   = "0x0000000000aa12e24c43369a03a4b916d3cd7ced"
	simCustody = "0x7000000000000000000000000000000000000a11"
	simWETH    = "0x4200000000000000000000000000000000000006"
	simUSDC    = "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
)

func pt(in, out int64) Point {
	return Point{uint256.NewInt(uint64(in)), uint256.NewInt(uint64(out))}
}

// simLadders: selling WETH at 3,000 USDC (1e18 -> 3000e6), 0.1% worse each further ETH; buying at 3,003.
func simLadders() [2][]Point {
	return [2][]Point{
		{pt(1e17, 300e6), pt(1e18, 3000e6), pt(2e18, 5997e6), pt(3e18, 8991e6)},
		{pt(300e6, 99_900_099_900_099_900), pt(3000e6, 999_000_999_000_999_000)},
	}
}

// simGas is the test state's gas (Extra.Gas), token 0 in and token 1 in.
var simGas = [2]int64{151_000, 143_000}

func simPool(t *testing.T, ladders [2][]Point, ts int64) entity.Pool {
	t.Helper()
	gas := simGas
	extra, err := json.Marshal(Extra{Ladders: ladders, TipCapWei: 1e8, ValidUntil: uint64(ts) + 20, Gas: &gas})
	require.NoError(t, err)
	staticExtra, err := json.Marshal(StaticExtra{Front: simFront, Listing: 1, Custody: simCustody, Door: simDoor})
	require.NoError(t, err)
	return entity.Pool{
		Address: simDoor, Exchange: DexType, Type: DexType, BlockNumber: 77, Timestamp: ts,
		Tokens: []*entity.PoolToken{
			{Address: simWETH, Decimals: 18, Swappable: true},
			{Address: simUSDC, Decimals: 6, Swappable: true},
		},
		Reserves:    entity.PoolReserves{"100000000000000000000", "1000000000000"},
		Extra:       string(extra),
		StaticExtra: string(staticExtra),
	}
}

func mustSim(t *testing.T, ladders [2][]Point) *PoolSimulator {
	t.Helper()
	s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: simPool(t, ladders, time.Now().Unix()),
		Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	return s
}

func calc(sim pool.IPoolSimulator, tokenIn, tokenOut string, amountIn *big.Int, limit pool.SwapLimitBig) (
	*pool.CalcAmountOutResult, error) {
	return sim.(*PoolSimulator).CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenOut:      tokenOut,
		Limit:         limit,
	})
}

func bi(s string) *big.Int {
	v, ok := new(big.Int).SetString(s, 10)
	if !ok {
		panic(s)
	}
	return v
}

func TestSimulatorIsExactAtSampledPoints(t *testing.T) {
	sim := mustSim(t, simLadders())
	for _, p := range simLadders()[0] {
		res, err := calc(sim, simWETH, simUSDC, p[0].ToBig(), nil)
		require.NoError(t, err)
		assert.Equal(t, p[1].ToBig(), res.TokenAmountOut.Amount)
		assert.Equal(t, simGas[0], res.Gas, "token 0 in")
	}
	res, err := calc(sim, simUSDC, simWETH, big.NewInt(3000e6), nil)
	require.NoError(t, err)
	assert.Equal(t, "999000999000999000", res.TokenAmountOut.Amount.String())
	assert.Equal(t, simGas[1], res.Gas, "token 1 in")
}

// Each direction is charged the state's own figure for it (Extra.Gas), and a state with a ladder and no figure is
// refused.
func TestSimulatorChargesEachDirectionsGas(t *testing.T) {
	p := simPool(t, simLadders(), time.Now().Unix())
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	res, err := calc(sim, simWETH, simUSDC, big.NewInt(1e18), nil)
	require.NoError(t, err)
	assert.Equal(t, simGas[0], res.Gas, "token 0 in")
	res, err = calc(sim, simUSDC, simWETH, big.NewInt(3000e6), nil)
	require.NoError(t, err)
	assert.Equal(t, simGas[1], res.Gas, "token 1 in")

	for name, gas := range map[string]*[2]int64{"none": nil, "one side's": {151_000, 0}, "negative": {-1, 143_000}} {
		var e Extra
		require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
		e.Gas = gas
		b, err := json.Marshal(e)
		require.NoError(t, err)
		bad := p
		bad.Extra = string(b)
		_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: bad})
		assert.ErrorIs(t, err, ErrInvalidState, "gas %s", name)
	}
}

// Between two points the chord, floored; under the first point and past the last nothing.
func TestSimulatorChordAndEdges(t *testing.T) {
	sim := mustSim(t, simLadders())

	res, err := calc(sim, simWETH, simUSDC, bi("1500000000000000000"), nil)
	require.NoError(t, err)
	assert.Equal(t, "4498499999", res.TokenAmountOut.Amount.String(), "shifted chord: 3000e6 + floor((0.5e18 - 16) * 2997e6 / 1e18)")

	res, err = calc(sim, simWETH, simUSDC, bi("1000000000000000001"), nil)
	require.NoError(t, err)
	assert.Equal(t, "3000000000", res.TokenAmountOut.Amount.String(), "floored")

	_, err = calc(sim, simWETH, simUSDC, big.NewInt(1e17-1), nil)
	assert.ErrorIs(t, err, ErrBelowFirstPoint)
	_, err = calc(sim, simWETH, simUSDC, bi("3000000000000000001"), nil)
	assert.ErrorIs(t, err, ladder.ErrAmountInTooLarge)
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(0), nil)
	assert.ErrorIs(t, err, ladder.ErrZeroAmountIn)
	_, err = calc(sim, simWETH, "0x9999999999999999999999999999999999999999", big.NewInt(1e18), nil)
	assert.ErrorIs(t, err, ladder.ErrInvalidToken)
}

// A span steeper than the one before it (more than the floors explain) is not concave there: it quotes the point
// below it, as does the span before it, whose chord the steeper one could not vouch for.
func TestSimulatorQuotesThePointBelowAcrossAConvexSpan(t *testing.T) {
	ladders := [2][]Point{{pt(100, 100), pt(200, 190), pt(300, 300), pt(400, 390)}, nil}
	sim := mustSim(t, ladders)
	c := sim.curves[0]
	assert.Equal(t, []bool{false, false, false, true}, c.chord)

	for amount, want := range map[int64]int64{150: 100, 250: 190, 350: 330} {
		res, err := calc(sim, simWETH, simUSDC, big.NewInt(amount), nil)
		require.NoError(t, err)
		assert.Equal(t, want, res.TokenAmountOut.Amount.Int64(), "amount %d", amount)
	}
	_, err := calc(sim, simUSDC, simWETH, big.NewInt(100), nil)
	assert.ErrorIs(t, err, ladder.ErrNoQuote, "an empty side quotes nothing")
}

// The front's walk floors a concave output, so the simulator, sampled from it, never pays more than it at any
// size: checked at random sizes against fake listings of random concave levels.
func TestSimulatorNeverQuotesAboveTheDoor(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	checked := 0
	for trial := range 200 {
		side := randomSide(rng)
		var points []Point
		for _, x := range sampleSizes(rng, side) {
			out, err := side.quote(big.NewInt(x))
			if err != nil {
				continue
			}
			points = append(points, Point{uint256.NewInt(uint64(x)), uint256.MustFromBig(out)})
		}
		// a fake side refuses under its minimum and past its last level only, so its passing sizes are one run
		sim := mustSim(t, [2][]Point{points, nil})
		for range 200 {
			x := rng.Int63n(side.rungs[len(side.rungs)-1].upTo*2) + 1
			res, err := calc(sim, simWETH, simUSDC, big.NewInt(x), nil)
			if err != nil {
				continue
			}
			want, err := side.quote(big.NewInt(x))
			require.NoError(t, err, "trial %d: the simulator quotes %d where the door refuses", trial, x)
			require.LessOrEqual(t, res.TokenAmountOut.Amount.Cmp(want), 0,
				"trial %d: at %d the simulator pays %s, the door %s", trial, x, res.TokenAmountOut.Amount, want)
			checked++
		}
	}
	assert.Greater(t, checked, 10_000, "most random sizes fall inside the sampled range")

	// The same on grids with a point on every rung boundary, against sides packed and walked as the front does
	// (fakeBook): 1 to 10 rungs, rungs of one price, rungs the fill memory used up, a single rung, a capped output. Each
	// is checked exactly at, one unit under and one unit over every boundary and every other point, and at random sizes.
	rng = rand.New(rand.NewSource(8))
	one := big.NewInt(1)
	atEdges, between, single, equal := 0, 0, 0, 0
	for trial := range 600 {
		b := randomBook(rng, trial%2 == 0)
		edges := b.edges()
		if len(edges) == 0 {
			continue
		}
		var sizes []*big.Int
		switch trial % 3 {
		case 0: // a first refresh's grid
			sizes = bookGrid(b, nil, true)
		case 1: // a later refresh's, sized from the ladder before it
			sizes = bookGrid(b, bookLadder(b, bookGrid(b, nil, true)), true)
		default: // the boundaries and a few sizes anywhere
			twice := new(big.Int).Lsh(edges[len(edges)-1], 1)
			for range rng.Intn(12) {
				sizes = withSize(sizes, new(big.Int).Add(new(big.Int).Rand(rng, twice), one))
			}
			sizes = withEdges(sizes, edges, true)
		}
		points := bookLadder(b, sizes)
		sim, in, out := bookSim(t, b, points)
		check := func(x *big.Int) bool {
			if x.Sign() <= 0 {
				return false
			}
			res, err := calc(sim, in, out, x, nil)
			if err != nil {
				return false
			}
			want, err := b.quote(x)
			require.NoError(t, err, "trial %d: the simulator quotes %s where the door refuses", trial, x)
			require.LessOrEqual(t, res.TokenAmountOut.Amount.Cmp(want), 0,
				"trial %d: at %s the simulator pays %s, the door %s", trial, x, res.TokenAmountOut.Amount, want)
			return true
		}
		quoted := 0
		for _, x := range append(append([]*big.Int{}, edges...), sizes...) {
			for _, d := range []int64{-1, 0, 1} {
				if check(new(big.Int).Add(x, big.NewInt(d))) {
					quoted++
				}
			}
		}
		atEdges += quoted
		twice := new(big.Int).Lsh(edges[len(edges)-1], 1)
		for range 100 {
			if check(new(big.Int).Add(new(big.Int).Rand(rng, twice), one)) {
				between++
				quoted++
			}
		}
		if quoted > 0 && len(b.sizes) == 1 {
			single++
		}
		if quoted > 0 && len(edges) > 1 && (b.lim != nil || slices.Contains(b.offsets[1:], 0)) {
			equal++
		}
	}
	assert.Greater(t, atEdges, 10_000, "sizes at and beside the points")
	assert.Greater(t, between, 10_000, "random sizes")
	assert.Greater(t, single, 20, "sides of a single rung")
	assert.Greater(t, equal, 50, "sides with rungs of one price")
}

func randomSide(rng *rand.Rand) fakeSide {
	n := 1 + rng.Intn(6)
	var rungs []fakeRung
	upTo := int64(0)
	num := int64(1_000_000 + rng.Intn(5_000_000))
	for range n {
		upTo += 1 + rng.Int63n(1e9)
		rungs = append(rungs, fakeRung{upTo: upTo, num: num, den: 1_000_000 + rng.Int63n(1000)})
		num -= rng.Int63n(num / 10)
	}
	return fakeSide{rungs: rungs, minOut: rng.Int63n(1_000_000)}
}

func sampleSizes(rng *rand.Rand, s fakeSide) []int64 {
	top := s.rungs[len(s.rungs)-1].upTo
	var xs []int64
	x := int64(1 + rng.Intn(1000))
	for x < top*3 {
		xs = append(xs, x)
		x = x*2 + rng.Int63n(x+1)
	}
	return xs
}

func TestSimulatorTakesOneFillADirection(t *testing.T) {
	sim := mustSim(t, simLadders())
	res, err := calc(sim, simWETH, simUSDC, big.NewInt(1e18), nil)
	require.NoError(t, err)
	cloned := sim.CloneState().(*PoolSimulator)
	cloned.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e18)},
		TokenAmountOut: *res.TokenAmountOut,
	})

	_, err = calc(cloned, simWETH, simUSDC, big.NewInt(1e18), nil)
	assert.ErrorIs(t, err, ErrSecondFill)
	_, err = calc(cloned, simUSDC, simWETH, big.NewInt(3000e6), nil)
	assert.NoError(t, err, "the other side keeps its own book")
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(1e18), nil)
	assert.NoError(t, err, "the original keeps its state")

	assert.Equal(t, "101000000000000000000", cloned.Info.Reserves[0].String())
	assert.Equal(t, "997000000000", cloned.Info.Reserves[1].String())
	assert.Equal(t, "100000000000000000000", sim.Info.Reserves[0].String())
}

// The payout comes from the listing's pool: no quote above its custody, and listings of one pool share the limit.
func TestSimulatorCustodyAndSharedLimit(t *testing.T) {
	p := simPool(t, simLadders(), time.Now().Unix())
	p.Reserves = entity.PoolReserves{"100000000000000000000", "4000000000"}
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(2e18), nil)
	assert.ErrorIs(t, err, ladder.ErrInsufficientLiquidity)

	limits := sim.CalculateLimit()
	assert.Equal(t, map[string]*big.Int{
		simCustody + ":" + simWETH: bi("999000999000999000"), // the ladder's top, under the custody
		simCustody + ":" + simUSDC: big.NewInt(4000e6),       // the custody, under the ladder's top
	}, limits)

	inv := invFromBig(limits)
	res, err := calc(sim, simWETH, simUSDC, big.NewInt(1e18), inv)
	require.NoError(t, err)
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e18)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapLimitBig:   inv,
	})
	assert.Equal(t, big.NewInt(1000e6), inv.GetLimit(simCustody+":"+simUSDC))

	// a second door on the same pool sees the custody the first spent
	other := simPool(t, simLadders(), time.Now().Unix())
	other.Address = "0x6666666666666666666666666666666666666666"
	sibling, err := NewPoolSimulator(pool.FactoryParams{EntityPool: other})
	require.NoError(t, err)
	_, err = calc(sibling, simWETH, simUSDC, big.NewInt(1e18), inv)
	assert.ErrorIs(t, err, pool.ErrNotEnoughInventory)
	_, err = calc(sibling, simWETH, simUSDC, big.NewInt(1e17), inv)
	assert.NoError(t, err)
}

// Route finding refuses a ladder older than maxAge; the indexer, with StaleCheck off, keeps pricing it.
func TestSimulatorStaleness(t *testing.T) {
	old := time.Now().Add(-maxAge - time.Second).Unix()
	_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: simPool(t, simLadders(), old),
		Opts: pool.FactoryOpts{StaleCheck: true}})
	assert.ErrorIs(t, err, ladder.ErrStale)

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: simPool(t, simLadders(), old)})
	require.NoError(t, err)
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(1e18), nil)
	assert.NoError(t, err)
}

func TestSimulatorRefusesAMalformedLadder(t *testing.T) {
	for name, l := range map[string][]Point{
		"input not rising": {pt(100, 10), pt(100, 11)},
		"output falling":   {pt(100, 10), pt(200, 9)},
		"zero output":      {pt(100, 0)},
		"missing amount":   {{uint256.NewInt(1), nil}},
		"too wide":         {{new(uint256.Int).Lsh(uint256.NewInt(1), 130), uint256.NewInt(1)}},
	} {
		_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: simPool(t, [2][]Point{l, nil}, time.Now().Unix())})
		assert.ErrorIs(t, err, ErrInvalidState, name)
	}
}

// The meta names what the adapter's data is built from, abi.encode(front, listing), and what the adapter may approve:
// always the front. The JSON keys are the encoder's contract: front and listing, no door or mode word.
func TestGetMetaInfo(t *testing.T) {
	sim := mustSim(t, simLadders())
	assert.Equal(t, PoolMeta{BlockNumber: 77, Front: simFront, Listing: 1, ApprovalAddress: simFront, TipCapWei: 1e8},
		sim.GetMetaInfo(simWETH, simUSDC))

	b, err := json.Marshal(sim.GetMetaInfo(simWETH, simUSDC))
	require.NoError(t, err)
	var keys map[string]any
	require.NoError(t, json.Unmarshal(b, &keys))
	got := make([]string, 0, len(keys))
	for k := range keys {
		got = append(got, k)
	}
	sort.Strings(got)
	assert.Equal(t, []string{"approvalAddress", "blockNumber", "front", "listing", "tipCapWei"}, got)
	assert.Equal(t, float64(1), keys["listing"])
	assert.Equal(t, simFront, keys["front"])
	assert.Equal(t, simFront, keys["approvalAddress"])
}

// The simulator is serialized field by field, unexported ones included, as pool-service ships it.
func TestSimulatorMsgpackRoundTrip(t *testing.T) {
	sim := mustSim(t, simLadders())
	var buf bytes.Buffer
	en := msgpack.NewEncoder(&buf)
	en.IncludeUnexported(true)
	en.SetForceAsArray(true)
	require.NoError(t, en.Encode(sim))

	var decoded PoolSimulator
	de := msgpack.NewDecoder(&buf)
	de.IncludeUnexported(true)
	de.SetForceAsArray(true)
	require.NoError(t, de.Decode(&decoded))
	for _, x := range []string{"100000000000000000", "1500000000000000000", "3000000000000000000"} {
		want, err := calc(sim, simWETH, simUSDC, bi(x), nil)
		require.NoError(t, err)
		got, err := calc(&decoded, simWETH, simUSDC, bi(x), nil)
		require.NoError(t, err)
		assert.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
	}
}

// Route finding quotes nothing past the last second the sampled word and depth certainly stand; the indexer, with
// StaleCheck off, keeps pricing the ladder.
func TestSimulatorValidUntil(t *testing.T) {
	now := time.Now().Unix()
	p := simPool(t, simLadders(), now)
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
	e.ValidUntil = uint64(now) - 1
	b, err := json.Marshal(e)
	require.NoError(t, err)
	p.Extra = string(b)

	_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	assert.ErrorIs(t, err, ladder.ErrStale, "built after the word's end")

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(1e18), nil)
	assert.NoError(t, err, "no StaleCheck")

	// built in time, quoted after the word's end
	sim = mustSim(t, simLadders())
	assert.True(t, sim.validAtMs(sim.validUntil*1000))
	assert.False(t, sim.validAtMs((sim.validUntil+1)*1000))
	sim.validUntil = uint64(now) - 1
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(1e18), nil)
	assert.ErrorIs(t, err, ladder.ErrStale)

	// a listing with no ladder has no word to bound it, and quotes nothing either way
	_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: simPool(t, [2][]Point{}, now),
		Opts: pool.FactoryOpts{StaleCheck: true}})
	assert.NoError(t, err)
}

// A fill lands some seconds after its route is built: route finding quotes only where the fill, landing within the
// state's allowance, still finds the word standing.
func TestSimulatorInclusionAllowance(t *testing.T) {
	now := uint64(time.Now().Unix())
	build := func(validUntil, allowance uint64, staleCheck bool) (*PoolSimulator, error) {
		p := simPool(t, simLadders(), int64(now))
		var e Extra
		require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
		e.ValidUntil, e.Allowance = validUntil, allowance
		b, err := json.Marshal(e)
		require.NoError(t, err)
		p.Extra = string(b)
		return NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: staleCheck}})
	}
	_, err := build(now+2, 3, true)
	assert.ErrorIs(t, err, ladder.ErrStale, "a fill landing in 3 s finds the word gone")

	sim, err := build(now+5, 3, true)
	require.NoError(t, err)
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(1e18), nil)
	assert.NoError(t, err)
	assert.True(t, sim.validAtMs((now+2)*1000))
	assert.False(t, sim.validAtMs((now+3)*1000), "lands at now+6, past the word")

	sim, err = build(now+2, 3, false)
	require.NoError(t, err, "no StaleCheck")
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(1e18), nil)
	assert.NoError(t, err)
}

// The pool's room for a token, which its listings share, may be under its balance (an outflow bucket, a cap, a fee
// owed): the shared limit is no more than what a ladder's last point proves the pool pays out, the larger of its
// listings' (max merge), so a route split across two listings of one pool never takes more than one could fill.
func TestSimulatorLimitIsWhatTheLadderProves(t *testing.T) {
	sim := mustSim(t, simLadders())
	assert.Equal(t, map[string]*big.Int{
		simCustody + ":" + simWETH: bi("999000999000999000"), // buying WETH: the ladder's top output
		simCustody + ":" + simUSDC: big.NewInt(8991e6),       // selling WETH
	}, sim.CalculateLimit())

	// a direction with no ladder proves nothing
	sim = mustSim(t, [2][]Point{simLadders()[0], nil})
	assert.Zero(t, sim.CalculateLimit()[simCustody+":"+simWETH].Sign())

	// two listings of one pool: the route takes no more of USDC than the larger ladder's top in all
	small := mustSim(t, [2][]Point{{pt(1e17, 300e6), pt(1e18, 3000e6)}, nil})
	large := mustSim(t, simLadders())
	limits := small.CalculateLimit()
	for k, v := range large.CalculateLimit() {
		if limits[k] == nil || v.Cmp(limits[k]) > 0 {
			limits[k] = v
		}
	}
	inv := invFromBig(limits)
	res, err := calc(large, simWETH, simUSDC, big.NewInt(3e18), inv)
	require.NoError(t, err)
	large.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(3e18)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapLimitBig:   inv,
	})
	_, err = calc(small, simWETH, simUSDC, big.NewInt(1e17), inv)
	assert.ErrorIs(t, err, pool.ErrNotEnoughInventory, "the larger ladder's top is spent")
}

// fillSim applies a quoted fill of sim to its state and the shared limit, as route finding does.
func fillSim(t *testing.T, sim *PoolSimulator, tokenIn, tokenOut string, amountIn *big.Int, inv pool.SwapLimitBig) {
	t.Helper()
	res, err := calc(sim, tokenIn, tokenOut, amountIn, inv)
	require.NoError(t, err)
	sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo, SwapLimitBig: inv})
}

// A pool's room for a token may be its outflow bucket, which time alone refills. So a fill that pays the pool the token
// gives none of it back: what a route takes of it across the pool's listings stays within what one ladder proves.
func TestSimulatorAnInflowAddsNothingToTheSharedLimit(t *testing.T) {
	const third = "0x1111111111111111111111111111111111111111"
	listing := func(address string, ladders [2][]Point, base string) *PoolSimulator {
		p := simPool(t, ladders, time.Now().Unix())
		p.Address, p.Tokens[0].Address = address, base
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		return sim
	}
	first := listing("0x7777777777777777777777777777777777777777", simLadders(), simWETH)
	second := listing("0x8888888888888888888888888888888888888888", simLadders(), simWETH)
	back := listing("0x9999999999999999999999999999999999999999", [2][]Point{nil, simLadders()[1]}, third)
	inv := sharedLimit(first, second, back)
	room := big.NewInt(8991e6)
	require.Equal(t, room, inv.GetLimit(first.limitKey(1)))

	fillSim(t, first, simWETH, simUSDC, big.NewInt(3e18), inv)
	require.Zero(t, inv.GetLimit(first.limitKey(1)).Sign(), "the first listing took it all")
	fillSim(t, back, simUSDC, third, big.NewInt(3000e6), inv)
	assert.Zero(t, inv.GetLimit(first.limitKey(1)).Sign(), "the pool is paid USDC, and its room for it is as it was")
	_, err := calc(second, simWETH, simUSDC, big.NewInt(1e17), inv)
	assert.ErrorIs(t, err, pool.ErrNotEnoughInventory)
}

// A limit that names no room for the pool's token bounds nothing: the pool's own balance still does. The router's
// limiter of a source that takes one swap a route is such a one until its swap is done, and zero from then on.
func TestSimulatorTakesALimitWithoutARoom(t *testing.T) {
	size := big.NewInt(1e18)
	sim := mustSim(t, simLadders())
	want, err := calc(sim, simWETH, simUSDC, size, nil)
	require.NoError(t, err)
	inv := invFromBig(map[string]*big.Int{simCustody + ":" + simWETH: bi("1000000000000000000")})
	once := pool.AsSwapLimitBig(swaplimit.NewSingleSwapLimit(DexType))
	for name, limit := range map[string]pool.SwapLimitBig{"another token's room alone": inv, "one swap a route": once} {
		got, err := calc(sim, simWETH, simUSDC, size, limit)
		require.NoError(t, err, name)
		assert.Equal(t, want.TokenAmountOut, got.TokenAmountOut, name)
	}

	fillSim(t, sim, simWETH, simUSDC, size, once)
	other := mustSim(t, simLadders())
	_, err = calc(other, simWETH, simUSDC, size, once)
	assert.ErrorIs(t, err, pool.ErrNotEnoughInventory, "the route's one swap is done")
}
