package efficientprop

import (
	"bytes"
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/msgpack/v5"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// planSelector is the tip-taking quoteFrom's.
var planSelector = hexutil.Encode(frontABI.Methods["quoteFrom"].ID)

// bothClasses is a credit listing's gas, either input: inside the custody and on the credit route.
var bothClasses = [2][2]int64{{gasCustody, gasRoute}, {gasCustody, gasRoute}}

// creditChain is the tracked listing on Ethereum with credit mode 2, its pool borrowing at one lender (lentBy).
func creditChain() *fakeChain {
	chain := ethChain()
	lentBy(chain, fakeLender{0, 1, 0})
	return chain
}

// lentBy gives listing 1 of c credit mode 2, its WETH-in side routed past 2 WETH (custody fills up to there), and its
// pool 7,000 USDC, under what the side's top pays, and the lenders given.
func lentBy(c *fakeChain, lenders ...fakeLender) {
	l := c.listings[1]
	l.view.CreditMode = 2
	l.route[0] = &fakeRoute{custodyTo: 2e18}
	c.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(7_000e6)
	c.lenders = map[common.Address][]fakeLender{testPoolA: lenders}
}

// creditTrack refreshes listing 1 of chain under a /state answer for block 1235 (carry: its word carries), and answers
// the state, the node and the target block's second.
func creditTrack(t *testing.T, chain *fakeChain, carry bool) (entity.Pool, *node, uint64) {
	t.Helper()
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	slot := slotAfter(n.time)
	st.set(slot, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, carry)})
	cfg := ethConfig(st.URL)
	p := ethListed(t, n, cfg)
	return ethTrack(t, n, cfg, p), n, slotTime(slot)
}

// A listing with a credit mode asks for no setting. Each sampled size is
// classed by the front's plan, asked beside the door's quote in the target block (PLAN_ONLY, the door the taker): the
// ladder pays the door's answer at every point, custody points first, then routed ones, and the step between is
// marked. The ladders ride in the state's credit data alone, so a simulator that predates it quotes nothing. A side's
// reserve is the pool's balance, or its ladder's top where a route pays past that.
func TestCreditListingIsQuotedWithEachSizesClass(t *testing.T) {
	chain := creditChain()
	got, n, target := creditTrack(t, chain, false)
	e := extraOf(t, got)
	require.NotNil(t, e.Credit)
	assert.Equal(t, uint8(2), e.CreditMode)
	assert.Empty(t, e.Ladders[0], "no ladder where a simulator that predates credit data reads one")
	assert.Empty(t, e.Ladders[1])
	l := chain.listings[1]
	bid := e.Credit.Ladders[0]
	require.NotEmpty(t, bid)
	from := e.Credit.From[0]
	require.Greater(t, from, 0, "custody points first")
	require.Less(t, from, len(bid), "then routed points")
	for k, pt := range bid {
		want, err := chain.quoteAt(l, 0, pt[0].ToBig(), target, 1235)
		require.NoError(t, err)
		assert.Equal(t, want, pt[1].ToBig(), "the door's answer at %s", pt[0])
		assert.Equal(t, k >= from, pt[0].ToBig().Cmp(big.NewInt(2e18)) > 0, "the plan's class at %s", pt[0])
	}
	require.NotEmpty(t, e.Credit.Ladders[1])
	assert.Equal(t, len(e.Credit.Ladders[1]), e.Credit.From[1], "the side with no route has no routed point")
	assert.Equal(t, bothClasses, e.Credit.Gas)
	top := bid[len(bid)-1][1].ToBig()
	assert.Greater(t, top.Cmp(big.NewInt(7_000e6)), 0, "the route pays past the pool's balance")
	assert.Equal(t, entity.PoolReserves{"9000000000000000000", top.String()}, got.Reserves, "the pool's balance, and the route's top")

	// every plan read ran in the target block, at PLAN_ONLY and no tip, the door the taker
	plans := 0
	door := common.HexToAddress(got.Address)
	for _, c := range n.calls() {
		if len(c.data) < 4 || hexutil.Encode(c.data[:4]) != planSelector {
			continue
		}
		plans++
		assert.Equal(t, chain.front, c.to)
		assert.Equal(t, uint64(1235), c.number)
		args, err := frontABI.Methods["quoteFrom"].Inputs.Unpack(c.data[4:])
		require.NoError(t, err)
		assert.Equal(t, planOnly.ToBig(), args[4].(*big.Int))
		assert.Equal(t, door, args[5].(common.Address))
		assert.Equal(t, int64(1), args[3].(*big.Int).Int64())
	}
	assert.Equal(t, len(quotesAfter(n, 0))-countQuotesAtHead(n), plans, "one plan read beside each quote")

	// the simulator charges each class its gas, and quotes nothing across the step
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
	require.NoError(t, err)
	weth, usdc := hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])
	for k, pt := range bid {
		res, err := calc(sim, weth, usdc, pt[0].ToBig(), nil)
		require.NoError(t, err)
		assert.Equal(t, pt[1].ToBig(), res.TokenAmountOut.Amount)
		want := gasCustody
		if k >= from {
			want = gasRoute
		}
		assert.Equal(t, want, res.Gas, "the class of %s", pt[0])
	}
	between := new(big.Int).Add(bid[from-1][0].ToBig(), big.NewInt(1))
	_, err = calc(sim, weth, usdc, between, nil)
	assert.ErrorIs(t, err, ErrCreditStep)
	res, err := calc(sim, usdc, weth, e.Credit.Ladders[1][0][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, gasCustody, res.Gas, "the quote in, inside the custody")
	limits := limitsBig(sim)
	assert.Equal(t, bid[from-1][1].ToBig(), limits[sim.limitKey(1)], "the shared limit is the custody's last point")

	// a simulator that reads only the ladders a state held before credit data quotes nothing
	var old struct {
		Ladders [2][]Point `json:"l"`
	}
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &old))
	assert.Empty(t, old.Ladders[0])
	assert.Empty(t, old.Ladders[1])
}

// countQuotesAtHead is the door quotes the node answered outside the target block (none on a builder chain's refresh).
func countQuotesAtHead(n *node) int {
	k := 0
	for _, c := range quotesAfter(n, 0) {
		if c.number != 1235 && c.number != 1236 {
			k++
		}
	}
	return k
}

// Credit mode 3 routes every fill, what the custody holds too: at the most a fraction of a route's gas is charged for a
// size it could fill itself, so a listing with it is not quoted, nor its plan asked, for a reason no new block lifts.
func TestCreditModeThreeIsNotQuoted(t *testing.T) {
	chain := creditChain()
	chain.listings[1].view.CreditMode = 3
	chain.listings[1].route[0].custodyTo = 0
	got, n, _ := creditTrack(t, chain, false)
	e := extraOf(t, got)
	assert.Empty(t, e.Ladders[0])
	assert.Empty(t, e.Ladders[1])
	assert.Nil(t, e.Credit)
	assert.True(t, e.Idle)
	for _, c := range n.calls() {
		assert.NotEqual(t, planSelector, hexutil.Encode(c.data[:min(4, len(c.data))]))
	}
	_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
	require.NoError(t, err)
}

// Where a pool may not pay a fill straight from its own tokens (its cheap fill is off), the front sends every size of
// its listing through the pool's own swap, and that swap still pays from them what they cover, borrowing nothing. So on
// a side that is routed whole a size the pool's balance covers, to the unit, is charged that fill's figure, whatever
// the lender's, and one past the balance its lender's, each with the route's limit. On a side whose first sizes the
// pool pays straight, the routed ones are charged its lender's, whatever the balance covers.
func TestARouteThePoolsOwnTokensPayIsChargedLessThanALenders(t *testing.T) {
	const ownRoute int64 = 230_000
	for _, c := range []struct {
		name   string
		dir    int
		kind   uint8
		charge int64
	}{
		{"WETH in, Morpho Blue", 0, 0, gasRoute},
		{"WETH in, Venus", 0, lenderVenus, gasVenus},
		{"USDC in, Morpho Blue", 1, 0, gasRoute},
		{"USDC in, Venus", 1, lenderVenus, gasVenus},
	} {
		t.Run(c.name, func(t *testing.T) {
			chain := creditChain()
			lentBy(chain, fakeLender{0, 1, c.kind})
			tokens := [2]common.Address{testWETH, testUSDC}
			// custodyTo: up to where the pool pays the side straight; held: its balance of the token the side pays
			refresh := func(custodyTo int64, held *big.Int) (entity.Pool, Credit) {
				chain.listings[1].route = [2]*fakeRoute{}
				chain.listings[1].route[c.dir] = &fakeRoute{custodyTo: custodyTo}
				chain.balances[[2]common.Address{tokens[1-c.dir], testPoolA}] = held
				got, _, _ := creditTrack(t, chain, false)
				credit := extraOf(t, got).Credit
				require.NotNil(t, credit)
				require.NotEmpty(t, credit.Ladders[c.dir])
				return got, *credit
			}
			charges := func(got entity.Pool, credit Credit, held *big.Int) {
				sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
				require.NoError(t, err)
				for k, pt := range credit.Ladders[c.dir] {
					covered := pt[1].ToBig().Cmp(held) <= 0
					want := c.charge
					if covered {
						want = ownRoute
					}
					res, err := calc(sim, hexutil.Encode(tokens[c.dir][:]), hexutil.Encode(tokens[1-c.dir][:]),
						pt[0].ToBig(), nil)
					require.NoError(t, err)
					assert.Equal(t, want, res.Gas, "%s out, %s held", pt[1], held)
					assert.Equal(t, SwapInfo{Routed: !covered, GasLimit: gasLimitRoute}, res.SwapInfo)
					assert.Equal(t, covered, k < credit.From[c.dir])
				}
			}

			unit := big.NewInt(1)
			got, credit := refresh(0, unit)
			run := credit.Ladders[c.dir]
			require.Zero(t, credit.From[c.dir], "one unit covers no size")
			charges(got, credit, unit)

			top := run[len(run)-1][1].ToBig()
			for _, held := range []*big.Int{new(big.Int).Rsh(top, 1), new(big.Int).Sub(top, unit), top} {
				got, credit := refresh(0, held)
				run := credit.Ladders[c.dir]
				require.Equal(t, top, run[len(run)-1][1].ToBig())
				require.Positive(t, credit.From[c.dir], "%s held covers a size, charged its lender's", held)
				assert.Equal(t, held.Cmp(top) == 0, credit.From[c.dir] == len(run), "%s held of %s", held, top)
				charges(got, credit, held)
			}

			_, credit = refresh(run[len(run)/2][0].ToBig().Int64(), top)
			require.Positive(t, credit.From[c.dir])
			require.Less(t, credit.From[c.dir], len(credit.Ladders[c.dir]))
			assert.Equal(t, [2]int64{gasCustody, c.charge}, credit.Gas[c.dir], "a side routed in part")
		})
	}
}

// Where the source quotes none of the pool's lenders, a side the front routes whole is not quoted, whatever the pool's
// balance covers: its route may draw on such a lender as it lands.
func TestASideRoutedWholeWithNoLenderQuotedIsNotQuoted(t *testing.T) {
	chain := creditChain()
	lentBy(chain, fakeLender{0, 1, lenderMoolah})
	chain.listings[1].route[0] = &fakeRoute{}
	chain.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(40_000e6)
	got, _, _ := creditTrack(t, chain, false)
	credit := extraOf(t, got).Credit
	require.NotNil(t, credit)
	assert.Empty(t, credit.Ladders[0])
	assert.NotEmpty(t, credit.Ladders[1])
}

// A route that pays less than the custody's last point (its pool's fee) ends the ladder there: no routed point is
// quoted, and the side is charged the custody's gas alone. A routed size that pays more than that point despite the
// fee is a point, and the step below it is still not quoted: no chord crosses a fee.
func TestCreditRouteThatPaysLessEndsTheLadder(t *testing.T) {
	chain := creditChain()
	chain.listings[1].route[0].feePpm = 700_000
	got, _, _ := creditTrack(t, chain, false)
	e := extraOf(t, got)
	require.NotEmpty(t, e.Credit.Ladders[0])
	assert.Equal(t, len(e.Credit.Ladders[0]), e.Credit.From[0])
	for _, pt := range e.Credit.Ladders[0] {
		assert.LessOrEqual(t, pt[0].ToBig().Cmp(big.NewInt(2e18)), 0)
	}
	assert.Equal(t, "7000000000", got.Reserves[1], "the pool's balance")

	chain.listings[1].route[0].feePpm = 500_000
	got, _, target := creditTrack(t, chain, false)
	e = extraOf(t, got)
	bid, from := e.Credit.Ladders[0], e.Credit.From[0]
	require.Less(t, from, len(bid), "the top pays more than the custody's last point")
	require.Positive(t, from)
	for _, pt := range bid[from:] {
		want, err := chain.quoteAt(chain.listings[1], 0, pt[0].ToBig(), target, 1235)
		require.NoError(t, err)
		assert.Equal(t, want, pt[1].ToBig(), "the route's own answer, its fee taken")
	}
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
	require.NoError(t, err)
	mid := new(big.Int).Add(bid[from-1][0].ToBig(), bid[from][0].ToBig())
	_, err = calc(sim, hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:]), mid.Rsh(mid, 1), nil)
	assert.ErrorIs(t, err, ErrCreditStep)
}

// A size whose plan answer is neither the route's tag nor the door's own output is no point, and a side whose plan is
// not read has no ladder.
func TestCreditPlanThatDisagreesIsNoPoint(t *testing.T) {
	chain := creditChain()
	chain.listings[1].route[0].planWrong = true
	got, _, _ := creditTrack(t, chain, false)
	e := extraOf(t, got)
	require.NotEmpty(t, e.Credit.Ladders[0], "the routed sizes still are points")
	assert.Zero(t, e.Credit.From[0], "every point routed: no custody size agreed")
	for _, pt := range e.Credit.Ladders[0] {
		assert.Positive(t, pt[0].ToBig().Cmp(big.NewInt(2e18)))
	}
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
	require.NoError(t, err)
	res, err := calc(sim, hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:]), e.Credit.Ladders[0][0][0].ToBig(),
		nil)
	require.NoError(t, err)
	assert.Equal(t, gasRoute, res.Gas, "the route's gas from the first point")

	chain.listings[1].route[0].planWrong, chain.listings[1].route[0].planReverts = false, true
	got, _, _ = creditTrack(t, chain, false)
	e = extraOf(t, got)
	assert.Empty(t, e.Credit.Ladders[0])
	assert.NotEmpty(t, e.Credit.Ladders[1], "the other side's plan is read")
}

// Where the word carries, each size's class must be the same in the target block and the next: a size the front fills
// inside custody in one and routes in the other is no point, and the sizes it routes in both stay quoted past it.
func TestCreditClassThatFlipsInTheCarriedBlockIsNoPoint(t *testing.T) {
	chain := creditChain()
	chain.listings[1].view.Scopes = 2 | 8
	r := chain.listings[1].route[0]
	r.laterAt, r.laterTo = 1236, 1e18
	got, n, _ := creditTrack(t, chain, true)
	carried := 0
	for _, c := range n.calls() {
		if c.number == 1236 && len(c.data) >= 4 && hexutil.Encode(c.data[:4]) == planSelector {
			carried++
		}
	}
	require.Positive(t, carried, "the plan is asked in the carried block too")
	e := extraOf(t, got)
	run, from := e.Credit.Ladders[0], e.Credit.From[0]
	require.Positive(t, from)
	require.Less(t, from, len(run))
	assert.LessOrEqual(t, run[from-1][0].Uint64(), uint64(1e18), "inside the custody in both blocks")
	assert.Greater(t, run[from][0].Uint64(), uint64(2e18), "routed in both: no size whose class flips")

	// a route from the custody's cut in both blocks keeps its routed sizes
	r.laterAt = 0
	got, _, _ = creditTrack(t, chain, true)
	e = extraOf(t, got)
	assert.Less(t, e.Credit.From[0], len(e.Credit.Ladders[0]))
}

// creditPool is a builder state of the simulator's ladders with credit data: the WETH-in side routed from point
// from, each class's gas.
func creditPool(t *testing.T, from int, edit func(*Extra)) entity.Pool {
	t.Helper()
	p := simPool(t, simLadders(), time.Now().Unix())
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
	e.Builder, e.CreditMode = true, 2
	e.Credit = &Credit{Ladders: e.Ladders, From: [2]int{from, len(e.Ladders[1])},
		Gas: [2][2]int64{{171_000, 610_501}, {166_000, 187_000}}}
	e.Ladders = [2][]Point{}
	if edit != nil {
		edit(&e)
	}
	b, err := json.Marshal(e)
	require.NoError(t, err)
	p.Extra = string(b)
	return p
}

// The simulator takes a credit state, from a builder front or one read at the head, with each custody figure set, a
// route figure on every side that holds a routed point, each step inside its ladder, and no ladder of a listing with a
// credit mode without one. A fill in either direction ends both: a route moves the pool's debt, which both sides'
// quotes read.
func TestSimulatorCreditState(t *testing.T) {
	_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: creditPool(t, 2, func(e *Extra) {
		e.Builder, e.ValidUntilMs, e.AllowanceMs, e.Allowance = false, 0, 0, 1
	})})
	require.NoError(t, err, "a front read at the head")
	for name, edit := range map[string]func(*Extra){
		"no credit mode":           func(e *Extra) { e.CreditMode = 0 },
		"a custody figure missing": func(e *Extra) { e.Credit.Gas[1][0] = 0 },
		"a routed side's figure 0": func(e *Extra) { e.Credit.Gas[0][1] = 0 },
		"a negative route figure":  func(e *Extra) { e.Credit.Gas[1][1] = -1 },
		"a step past the end":      func(e *Extra) { e.Credit.From[0] = len(e.Credit.Ladders[0]) + 1 },
		"ladders in both":          func(e *Extra) { e.Ladders = e.Credit.Ladders },
		"a negative step":          func(e *Extra) { e.Credit.From[1] = -1 },
		"no credit data":           func(e *Extra) { e.Ladders, e.Credit = e.Credit.Ladders, nil },
	} {
		_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: creditPool(t, 2, edit)})
		assert.ErrorIs(t, err, ErrInvalidState, name)
	}

	// a side that holds no routed point needs no route figure
	_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: creditPool(t, 2,
		func(e *Extra) { e.Credit.Gas[1][1] = 0 })})
	require.NoError(t, err)

	// routed from the first point: every size the route's gas
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: creditPool(t, 0, nil)})
	require.NoError(t, err)
	for _, amount := range []int64{1e17, 5e17, 1e18, 3e18} {
		res, err := calc(sim, simWETH, simUSDC, big.NewInt(amount), nil)
		require.NoError(t, err)
		assert.Equal(t, int64(610_501), res.Gas)
	}

	// routed from point 2 (2 WETH): a chord inside the custody, nothing between 1 and 2 WETH, the route's gas from 2
	sim, err = NewPoolSimulator(pool.FactoryParams{EntityPool: creditPool(t, 2, nil)})
	require.NoError(t, err)
	res, err := calc(sim, simWETH, simUSDC, big.NewInt(5e17), nil)
	require.NoError(t, err)
	assert.Equal(t, int64(171_000), res.Gas)
	_, err = calc(sim, simWETH, simUSDC, big.NewInt(15e17), nil)
	assert.ErrorIs(t, err, ErrCreditStep)
	res, err = calc(sim, simWETH, simUSDC, big.NewInt(2e18), nil)
	require.NoError(t, err)
	assert.Equal(t, int64(610_501), res.Gas)
	res, err = calc(sim, simWETH, simUSDC, big.NewInt(25e17), nil)
	require.NoError(t, err)
	assert.Equal(t, int64(610_501), res.Gas)

	updateBig(sim, pool.TokenAmount{Token: simWETH, Amount: big.NewInt(2e18)}, pool.TokenAmount{Token: simUSDC, Amount: res.TokenAmountOut.Amount}, nil, nil)
	_, err = calc(sim, simUSDC, simWETH, big.NewInt(300e6), nil)
	assert.ErrorIs(t, err, ErrSecondFill, "the other side after a route")

	// the credit state survives the simulator's serialization
	sim, err = NewPoolSimulator(pool.FactoryParams{EntityPool: creditPool(t, 2, nil)})
	require.NoError(t, err)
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
	for _, amount := range []int64{5e17, 2e18, 25e17} {
		want, err := calc(sim, simWETH, simUSDC, big.NewInt(amount), nil)
		require.NoError(t, err)
		got, err := calc(&decoded, simWETH, simUSDC, big.NewInt(amount), nil)
		require.NoError(t, err)
		assert.Equal(t, want.Gas, got.Gas)
		assert.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
	}
	_, err = calc(&decoded, simWETH, simUSDC, big.NewInt(15e17), nil)
	assert.ErrorIs(t, err, ErrCreditStep)
}

// collectClassedRun keeps custody points, then routed points: a size that is no point ends the custody's part, and then
// the routed one.
func TestCollectClassedRun(t *testing.T) {
	sizes := []*big.Int{big.NewInt(1), big.NewInt(2), big.NewInt(3), big.NewInt(4), big.NewInt(5)}
	outs := []*big.Int{big.NewInt(10), big.NewInt(20), big.NewInt(30), big.NewInt(40), big.NewInt(50)}
	ok := []bool{true, true, true, true, true}
	run, from := collectClassedRun(u256s(sizes), u256s(outs), ok, []bool{false, false, true, false, true})
	assert.Len(t, run, 3, "a custody point after a routed one ends the run")
	assert.Equal(t, 2, from)
	run, from = collectClassedRun(u256s(sizes), u256s(outs), ok, nil)
	assert.Len(t, run, 5)
	assert.Equal(t, 5, from)
	run, from = collectClassedRun(u256s(sizes), u256s(outs), ok, []bool{true, true, true, true, true})
	assert.Len(t, run, 5)
	assert.Zero(t, from)
	falling := []*big.Int{big.NewInt(10), big.NewInt(20), big.NewInt(15), big.NewInt(40), big.NewInt(50)}
	run, from = collectClassedRun(u256s(sizes), u256s(falling), ok, []bool{false, false, true, true, true})
	require.Len(t, run, 4, "a routed size that pays less than the custody is no point")
	assert.Equal(t, uint64(4), run[2][0].Uint64())
	assert.Equal(t, 2, from)
	run, from = collectClassedRun(u256s(sizes[:3]), u256s(falling), ok, []bool{false, false, true})
	assert.Len(t, run, 2)
	assert.Equal(t, 2, from)
	run, _ = collectClassedRun(u256s(sizes), u256s(falling), ok, []bool{false, true, true, true, true})
	assert.Len(t, run, 2, "a route's own falling output ends the run")
	refused := []bool{true, false, true, true, true}
	run, from = collectClassedRun(u256s(sizes), u256s(outs), refused, nil)
	assert.Len(t, run, 1, "a custody size past a refused one is no point")
	assert.Equal(t, 1, from)
	run, from = collectClassedRun(u256s(sizes), u256s(outs), refused, []bool{false, false, false, true, true})
	require.Len(t, run, 3, "the routed sizes past a refused one, and no custody size between them")
	assert.Equal(t, uint64(4), run[1][0].Uint64())
	assert.Equal(t, 1, from)
	run, from = collectClassedRun(u256s(sizes), u256s(outs), refused, []bool{true, true, true, true, true})
	assert.Len(t, run, 1, "a refused size after a routed one ends the run")
	assert.Zero(t, from)

	// classify: tagged and nonzero routes; untagged and equal is custody; anything else no point
	tag := func(v int64) *big.Int { return new(big.Int).Or(big.NewInt(v), routedTagTest) }
	classed, routed := classify([2][]*uint256.Int{u256s([]*big.Int{big.NewInt(10), big.NewInt(20), big.NewInt(30), big.NewInt(40), nil})},
		[2][]*uint256.Int{u256s([]*big.Int{big.NewInt(10), tag(25), big.NewInt(31), tag(0), big.NewInt(50)})})
	assert.Equal(t, u256s([]*big.Int{big.NewInt(10), big.NewInt(20), nil, nil, nil}), classed[0])
	assert.Equal(t, []bool{false, true, false, false, false}, routed[0])
}

func invFromBig(limits map[string]*big.Int) pool.SwapLimit {
	return swaplimit.NewInventory(DexType, swaplimit.ToU256Balances(limits))
}

// sharedLimit is the route's shared limits of sims, merged as route finding merges them.
func sharedLimit(sims ...*PoolSimulator) pool.SwapLimit {
	limits := map[string]*uint256.Int{}
	for _, sim := range sims {
		pool.MergeSwapLimits(limits, pool.AsIPoolSim(sim))
	}
	return swaplimit.NewInventory(DexType, limits)
}

// A credit route is quoted only on a pool no fill of the route has touched, past the pool's balance, and once taken
// closes the pool to every listing of it in that route: the route moves the custody and the debt every one of them fills
// from. A credit listing's custody fills share the pool's limit with
// its other listings, as any listing's do: the custody's last point, never the route's reach.
// A route pays past the pool's balance, which the token limit never holds it to, while custody fills of the pool's
// listings share that balance. A second swap on the source after a route is the route finder's to refuse.
func TestCreditRoutePaysPastTheCustody(t *testing.T) {
	p := creditPool(t, 2, nil)
	p.Reserves = entity.PoolReserves{"100000000000000000000", "7000000000"}
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	inv := sharedLimit(sim)
	assert.Equal(t, big.NewInt(3_000e6), inv.GetLimit(sim.limitKey(1)).ToBig(), "the custody, never the route's reach")

	res, err := calc(sim, simWETH, simUSDC, big.NewInt(3e18), inv)
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(8991e6), res.TokenAmountOut.Amount, "past the 7,000 the pool holds")
	assert.Equal(t, SwapInfo{Routed: true}, res.SwapInfo)
	assert.True(t, valueobject.IsSingleSwapSource(DexType))
}

// The front's plan holds a route to the output token's cap where the door's preview does not: past it the plan answers
// 0 while the door routes, and the size is no point, which ends the run there.
func TestCreditPlanHeldToTheOutCapIsNoPoint(t *testing.T) {
	chain := creditChain()
	got, _, _ := creditTrack(t, chain, false)
	e := extraOf(t, got)
	bid, from := e.Credit.Ladders[0], e.Credit.From[0]
	require.Less(t, from, len(bid), "the top routes")
	capOut := new(big.Int).Sub(bid[len(bid)-1][1].ToBig(), big.NewInt(1))
	chain.listings[1].route[0].planCapOut = capOut

	got, _, target := creditTrack(t, chain, false)
	e = extraOf(t, got)
	capped := e.Credit.Ladders[0]
	require.Len(t, capped, len(bid)-1, "the top, past the plan's cap, is no point")
	assert.Equal(t, min(from, len(capped)), e.Credit.From[0])
	for k, pt := range capped {
		assert.Equal(t, bid[k], pt)
		assert.LessOrEqual(t, pt[1].ToBig().Cmp(capOut), 0)
	}
	// the door still routes the top: the plan, not the door, refused it
	top, err := chain.quoteAt(chain.listings[1], 0, bid[len(bid)-1][0].ToBig(), target, 1235)
	require.NoError(t, err)
	assert.Positive(t, top.Sign())
}

// A credit listing's ladder is bounded by its side's doorView "left" just like a plain listing: if a door's output
// exceeds lefts[dir], that direction's credit ladder is dropped while the other side stands.
func TestCreditLadderExceedingLeftsIsDropped(t *testing.T) {
	chain := creditChain()
	l := chain.listings[1]
	// Bid pays USDC with explicit boardExp=4 (non-zero so fakeListing keeps it): m=100, x=0 -> total=100 * 10^4 =
	// 1,000,000 wei (1 USDC), far below creditChain's 14,967 USDC top quote; ask m=511, x=15 stays well within left.
	l.view.PairWord = u256(qhPairWord(24, 12, 4))
	l.high = qhHigh(qhSide{m: 100, x: 0, tier: 7, rungs: 1}, qhSide{m: 511, x: 15, tier: 7, rungs: 1})
	got, _, _ := creditTrack(t, chain, false)
	e := extraOf(t, got)
	require.NotNil(t, e.Credit)
	assert.Empty(t, e.Credit.Ladders[0], "credit bid ladder exceeding lefts[0] must be dropped")
	assert.NotEmpty(t, e.Credit.Ladders[1], "credit ask ladder within lefts[1] stays published")
}

// Where the carried block refuses every size of a side, the side keeps the target block's ladder and classes, valid
// to the target block's second, as any listing's does.
func TestCreditCarriedBlockThatRefusesKeepsTheTargetBlock(t *testing.T) {
	chain := creditChain()
	chain.listings[1].view.Scopes = 2 | 8
	n := builderNode(t, chain, 1234)
	slot := slotAfter(n.time)
	chain.listings[1].shrinkAt, chain.listings[1].shrinkTo = slotTime(slot)+12, 0
	st := newStateServer(t)
	st.set(slot, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
	cfg := ethConfig(st.URL)
	got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
	e := extraOf(t, got)
	bid := e.Credit.Ladders[0]
	require.NotEmpty(t, bid)
	from := e.Credit.From[0]
	assert.Positive(t, from)
	assert.Less(t, from, len(bid))
	assert.Equal(t, slotTime(slot)-1, e.ValidUntil, "the target block alone")
	for k, pt := range bid {
		want, err := chain.quoteAt(chain.listings[1], 0, pt[0].ToBig(), slotTime(slot), 1235)
		require.NoError(t, err)
		assert.Equal(t, want, pt[1].ToBig())
		assert.Equal(t, k >= from, pt[0].ToBig().Cmp(big.NewInt(2e18)) > 0)
	}
}

// A listing's lenders cost their fills differently, and the front's plan tells a route from a custody fill and nothing
// of the lender: a route is charged the least fill's gas and carries a limit the dearest fits. A size quoted inside the
// custody carries it too: the front classes a fill as it lands, and another fill may have taken the custody first.
func TestEverySizeOfACreditListingCarriesTheRoutesLimit(t *testing.T) {
	limit := [2]int64{1_400_000, 0}
	p := creditPool(t, 2, func(e *Extra) { e.Credit.Limit = &limit })
	p.Reserves = entity.PoolReserves{"100000000000000000000", "7000000000"}
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	res, err := calc(sim, simWETH, simUSDC, big.NewInt(3e18), nil)
	require.NoError(t, err)
	assert.Equal(t, int64(610_501), res.Gas, "the charge is the route's figure")
	assert.Equal(t, SwapInfo{Routed: true, GasLimit: 1_400_000}, res.SwapInfo)
	res, err = calc(sim, simWETH, simUSDC, big.NewInt(1e18), nil)
	require.NoError(t, err)
	assert.Equal(t, int64(171_000), res.Gas, "the custody's charge")
	assert.Equal(t, SwapInfo{GasLimit: 1_400_000}, res.SwapInfo, "the route's limit")

	low := [2]int64{610_500, 0}
	_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: creditPool(t, 2, func(e *Extra) { e.Credit.Limit = &low })})
	assert.ErrorIs(t, err, ErrInvalidState, "a limit under the gas it covers")
}

// On a front read at the head (Base, a storage build) a listing with a credit mode is quoted as on a builder front:
// each sampled size classed by the front's plan beside the door's quote, at the head and at every moment the window
// samples, the ladders in the state's credit data alone.
func TestCreditListingOnAFrontReadAtTheHead(t *testing.T) {
	chain := trackedChain()
	lentBy(chain, fakeLender{0, 1, 0})
	n := chain.node(t, 900)
	p := listed(t, n)
	before := len(n.calls())
	got := track(t, n, p)
	e := extraOf(t, got)
	assert.False(t, e.Builder)
	require.NotNil(t, e.Credit)
	assert.Empty(t, e.Ladders[0], "the ladders ride in the credit data alone")
	bid := e.Credit.Ladders[0]
	require.NotEmpty(t, bid)
	from := e.Credit.From[0]
	require.Greater(t, from, 0, "custody points first")
	require.Less(t, from, len(bid), "then routed points")
	for k, pt := range bid {
		assert.Equal(t, k >= from, pt[0].ToBig().Cmp(big.NewInt(2e18)) > 0, "the plan's class at %s", pt[0])
	}
	assert.Equal(t, bothClasses, e.Credit.Gas)
	assert.NotZero(t, e.ValidUntil)
	plans := 0
	for _, c := range n.calls()[before:] {
		if len(c.data) >= 4 && hexutil.Encode(c.data[:4]) == planSelector {
			plans++
			assert.Equal(t, chain.front, c.to)
		}
	}
	assert.Positive(t, plans, "each size's class is asked of the front's plan")

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
	require.NoError(t, err)
	res, err := calc(sim, hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:]), bid[len(bid)-1][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, gasRoute, res.Gas, "a routed size is charged the route's gas")
}

// A listing with a credit mode asks each size's plan beside its quote ahead too: its refresh under the maker's next
// post takes its pinned read, plans and all, from the head read, and its state, each size's class with it, is the one
// a tracker that asked nothing ahead reads.
func TestCreditListingPrefetchedReadIsTheReadItSaves(t *testing.T) {
	chain := creditChain()
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	slot := slotAfter(n.time)
	post := func(k int) {
		w := deskSlot0(1235, false)
		w.SetBit(w, 100+k, 1)
		st.set(slot, 1235, map[common.Address]*big.Int{testCellA: w})
	}
	cfg := ethConfig(st.URL)
	clock := time.Now()
	refresh := func(tr *PoolTracker, p entity.Pool) (entity.Pool, int) {
		t.Helper()
		clock = clock.Add(time.Second)
		before := n.requestCounts()["eth_call"]
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		return got, n.requestCounts()["eth_call"] - before
	}
	tr := ethTracker(t, n, cfg, clock)
	tr.now = func() time.Time { return clock }
	post(1)
	first, _ := refresh(tr, ethListed(t, n, cfg))
	e := extraOf(t, first)
	require.NotNil(t, e.Credit)
	require.Less(t, e.Credit.From[0], len(e.Credit.Ladders[0]), "routed points")

	post(2)
	got, calls := refresh(tr, first)
	assert.Equal(t, 1, calls, "the pinned read and its plans asked ahead in the head read")
	fresh := ethTracker(t, n, cfg, clock)
	want, _ := refresh(fresh, first)
	require.NotNil(t, extraOf(t, want).Credit)
	assert.Equal(t, want.Extra, got.Extra, "the state a tracker that asked nothing ahead reads")
	assert.Equal(t, want.Reserves, got.Reserves)
	assert.Equal(t, want.BlockNumber, got.BlockNumber)
	assert.Equal(t, want.Timestamp, got.Timestamp)
}

// A credit listing's own tokens end inside its side, where no read says, and its lender may fund less than the side.
// Within a few refreshes its ladder's own part reaches that end and its routed part starts there, whatever bounds the
// own part (the pool's balance, or a bucket below it) and whatever the route's fee, every point the door's answer and
// its class. The routed part ends at the side's end, or for a side its lender bounds within a step of the lender's. The
// same goes for a pool whose cheap fill is off, whose front routes the own part too.
func TestCreditListingIsQuotedAboutTheEndOfItsOwnTokens(t *testing.T) {
	wethIn := []fakeRung{{1e18, 3000, 1e12}, {9e18, 2999, 1e12}}
	usdcIn := []fakeRung{{30_000e6, 333_333_333, 1}, {1_500_000e6, 333_300_000, 1}}
	for _, c := range []struct {
		name      string
		dir       int
		rungs     []fakeRung
		own       int64    // the most the pool fills from its own tokens
		held      *big.Int // its balance of the token paid
		reach     int64    // the most its lender funds; 0: the whole side
		feePpm    int64
		kind      uint8
		refreshes int
		cheapOff  bool
	}{
		{"the quote in", 1, usdcIn, 360_000e6, bi("119988999990000000000"), 0, 0, 1, 3, false},
		{"the base in", 0, wethIn, 35e17, big.NewInt(10_497_500_000), 0, 0, 1, 3, false},
		{"a route that takes 1%", 0, wethIn, 35e17, big.NewInt(10_497_500_000), 0, 10_000, 1, 4, false},
		{"a lender short of the side", 0, wethIn, 26e17, big.NewInt(7_798_400_000), 49e17, 0, 1, 5, false},
		{"a lender whose loans are not quoted", 0, wethIn, 35e17, big.NewInt(10_497_500_000), 0, 0, 3, 4, false},
		{"a bucket below the balance", 0, wethIn, 35e17, big.NewInt(25_000e6), 0, 0, 1, 12, false},
		{"a bucket and a route that takes 1%", 0, wethIn, 35e17, big.NewInt(25_000e6), 0, 10_000, 1, 12, false},
		{"no cheap fill, the quote in", 1, usdcIn, 360_000e6, bi("119988999990000000000"), 0, 0, 1, 3, true},
		{"no cheap fill, the base in", 0, wethIn, 35e17, big.NewInt(10_497_500_000), 0, 0, 1, 3, true},
		{"no cheap fill, a lender short of the side", 0, wethIn, 26e17, big.NewInt(7_798_400_000), 49e17, 0, 1, 5, true},
	} {
		chain := trackedChain()
		lentBy(chain, fakeLender{0, 1, c.kind})
		l := chain.listings[1]
		l.sides[c.dir] = fakeSide{rungs: c.rungs, minOut: 1}
		l.route = [2]*fakeRoute{}
		l.route[c.dir] = &fakeRoute{custodyTo: c.own, routeTo: c.reach, feePpm: c.feePpm}
		if c.cheapOff {
			l.route[c.dir].custodyTo = 0
		}
		chain.balances[[2]common.Address{[2]common.Address{testUSDC, testWETH}[c.dir], testPoolA}] = c.held
		whole := c.rungs[len(c.rungs)-1].upTo
		if c.reach != 0 {
			// the door answers the pool's own part where its lender cannot fund the side
			l.outCap[c.dir], l.fillableUnderCap = c.held.Int64(), true
			whole = c.reach
		}
		n := chain.node(t, 900)
		p := listed(t, n)
		for range c.refreshes {
			p = track(t, n, p)
		}
		credit := extraOf(t, p).Credit
		require.NotNil(t, credit, c.name)
		run, from := credit.Ladders[c.dir], credit.From[c.dir]
		require.Positive(t, from, c.name)
		for k, pt := range run {
			want, err := chain.quoteAt(l, c.dir, pt[0].ToBig(), n.time, 900)
			require.NoError(t, err, c.name)
			assert.Equal(t, want, pt[1].ToBig(), "%s: the door's answer at %s", c.name, pt[0])
			assert.Equal(t, k >= from, pt[0].Uint64() > uint64(c.own), "%s: the class of %s", c.name, pt[0])
		}
		assert.Greater(t, run[from-1][0].Uint64(), uint64(c.own-c.own/100), "%s: its own part's end", c.name)
		if c.kind == lenderMoolah {
			assert.Len(t, run, from, c.name)
			continue
		}
		require.Less(t, from, len(run), c.name)
		assert.Less(t, run[from][0].Uint64(), uint64(c.own+c.own/100+c.own/1_000_000*c.feePpm*11/10),
			"%s: the first routed size", c.name)
		if c.reach == 0 {
			whole -= whole / 100
		} else {
			whole -= whole / 5
		}
		assert.Greater(t, run[len(run)-1][0].Uint64(), uint64(whole), "%s: the top", c.name)
	}
}

// Where its pool holds none of the token a side pays, a credit listing's side is routed whole. Its ladder climbs to
// within a sixteenth of what its lender funds and stays there: no refresh loses the size the one before it found. Where
// a fill then takes a tenth of that, the next refresh still quotes most of what is left.
func TestCreditSideOfAnEmptyPoolKeepsItsTop(t *testing.T) {
	for _, reach := range []int64{959e15, 12e17, 17e17, 31e17} {
		chain := trackedChain()
		lentBy(chain, fakeLender{0, 1, 1})
		l := chain.listings[1]
		l.route[0] = &fakeRoute{routeTo: reach}
		l.outCap[0], l.fillableUnderCap = 1, true // the door names no top: it answers the pool's own part, which is none
		chain.balances[[2]common.Address{testUSDC, testPoolA}] = new(big.Int)
		n := chain.node(t, 900)
		p := listed(t, n)
		var tops []uint64
		for range 12 {
			p = track(t, n, p)
			credit := extraOf(t, p).Credit
			require.NotNil(t, credit)
			require.NotEmpty(t, credit.Ladders[0])
			assert.Zero(t, credit.From[0], "every size is routed")
			top := credit.Ladders[0][len(credit.Ladders[0])-1]
			tops = append(tops, top[0].Uint64())
			assert.Equal(t, top[1].Dec(), p.Reserves[1], "the side's liquidity is what its lender pays: the pool holds none")
		}
		assert.IsNonDecreasing(t, tops, "a reach of %d", reach)
		assert.Greater(t, tops[len(tops)-1], uint64(reach/17*16), "a reach of %d", reach)

		left := reach / 10 * 9
		l.route[0].routeTo = left
		p = track(t, n, p)
		credit := extraOf(t, p).Credit
		require.NotNil(t, credit)
		require.NotEmpty(t, credit.Ladders[0])
		top := credit.Ladders[0][len(credit.Ladders[0])-1][0].Uint64()
		assert.LessOrEqual(t, top, uint64(left), "a reach of %d", left)
		assert.Greater(t, top, uint64(left/10*9), "a reach of %d, a tenth less than the refresh before found", left)
	}
}

// Where the end of its pool's own tokens moves inside the sampled window, a size between the two ends is inside the
// custody in one sample and routed in another, and is no point: the routed sizes past it stay quoted.
func TestCreditListingKeepsItsRoutedSizesWhereItsOwnEndMoves(t *testing.T) {
	const own = 35e17
	chain := trackedChain()
	lentBy(chain, fakeLender{0, 1, 1})
	l := chain.listings[1]
	l.sides[0] = fakeSide{rungs: []fakeRung{{1e18, 3000, 1e12}, {9e18, 2999, 1e12}}, minOut: 1}
	l.route = [2]*fakeRoute{{custodyTo: own}, nil}
	chain.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(25_000e6)
	n := chain.node(t, 900)
	p := listed(t, n)
	for range 12 {
		p = track(t, n, p)
	}
	for _, perMille := range []int64{0, 2, 5, 20} {
		later := int64(own + own/1000*perMille)
		l.route[0].laterAt, l.route[0].laterTo = n.block+1, later
		credit := extraOf(t, track(t, n, p)).Credit
		run, from := credit.Ladders[0], credit.From[0]
		require.Positive(t, from)
		require.Less(t, from, len(run), "routed sizes, the end %d per mille later", perMille)
		assert.LessOrEqual(t, run[from-1][0].Uint64(), uint64(own), "inside the custody in every sample")
		assert.Greater(t, run[from][0].Uint64(), uint64(later), "routed in every sample")
		assert.Greater(t, run[len(run)-1][0].Uint64(), uint64(89e17), "the side's top")
	}
}

// Once it has a ladder, a credit listing asks nothing past its side's last level, so the sizes about its own tokens'
// end leave a side no more of them than the old grid's most.
func TestCreditListingAsksNothingPastItsSide(t *testing.T) {
	const whole = 4_997_120_000_000_000_000 // 14,991.36 USDC at 3,000
	for _, c := range []struct {
		name  string
		reach int64
	}{{"a lender that funds the side", 0}, {"a lender short of it", 31e17}} {
		chain := trackedChain()
		lentBy(chain, fakeLender{0, 1, 0})
		l := chain.listings[1]
		l.view.PairWord = u256(qhPairWord(12, 12, 4))
		l.high = qhHigh(qhSide{m: 366, x: 6, tier: 7, rungs: 1}, qhSide{m: 511, x: 15, tier: 7, rungs: 1})
		l.settings = shl(5|7<<18, 160)
		l.sides[0] = fakeSide{rungs: []fakeRung{{whole, 3000, 1e12}}, minOut: 50e6}
		if l.route[0].routeTo = c.reach; c.reach != 0 {
			l.outCap[0], l.fillableUnderCap = 6_000e6, true
		}
		n := chain.node(t, 1234)
		p := track(t, n, listed(t, n))
		for range 5 {
			before := len(n.calls())
			p = track(t, n, p)
			asked := quotedSizes(t, n, before)[0]
			assert.LessOrEqual(t, len(asked), 22, c.name)
			for s := range asked {
				assert.LessOrEqual(t, bi(s).Cmp(big.NewInt(whole+whole/1000)), 0, "%s: %s", c.name, s)
			}
		}
		credit := extraOf(t, p).Credit
		require.Less(t, credit.From[0], len(credit.Ladders[0]), c.name)
	}
}
