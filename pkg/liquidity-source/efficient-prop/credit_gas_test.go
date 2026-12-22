package efficientprop

import (
	"math/big"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// lenderRows are a front's figures for version 5's pools by lender (creditGas), of two kinds no built-in row has: kind
// 2's custody fill costs the least of the two, and kind 16's route, whose limit is the higher.
const lenderRows = `{"creditGas":[` +
	`{"poolCodeVersion":5,"lender":2,"custody":131000,"route":900000,"routeLimit":1600000},` +
	`{"poolCodeVersion":5,"lender":16,"custody":133000,"route":700000,"routeLimit":1900000}]}`

// lentBy gives listing 1 of c a credit mode, its WETH-in side routed past 2 WETH, and its pool the lenders given.
func lentBy(c *fakeChain, lenders ...fakeLender) {
	l := c.listings[1]
	l.view.CreditMode = 2
	l.route[0] = &fakeRoute{custodyTo: 2e18}
	c.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(7_000e6)
	c.lenders = map[common.Address][]fakeLender{testPoolA: lenders}
}

// chargedByLender checks p's state: quoted inside the custody at custody, and where route is not 0 routed too, at route,
// each size with the gas limit limit.
func chargedByLender(t *testing.T, p entity.Pool, custody, route, limit int64) {
	t.Helper()
	e := extraOf(t, p)
	require.NotNil(t, e.Credit)
	assert.False(t, e.Idle)
	assert.Equal(t, [2][2]int64{{custody, route}, {custody, route}}, e.Credit.Gas)
	bid, from := e.Credit.Ladders[0], e.Credit.From[0]
	require.Positive(t, from, "sizes inside the custody")
	assert.Equal(t, route > 0, from < len(bid), "routed sizes where every lender is measured, and only there")
	require.NotEmpty(t, e.Credit.Ladders[1])

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	res, err := calc(sim, simWETH, simUSDC, bid[0][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, custody, res.Gas)
	assert.Equal(t, SwapInfo{GasLimit: limit}, res.SwapInfo, "the front may route it as it lands")
	if route == 0 {
		assert.Nil(t, e.Credit.Limit)
		return
	}
	require.NotNil(t, e.Credit.Limit)
	assert.Equal(t, [2]int64{limit, limit}, *e.Credit.Limit)
	res, err = calc(sim, simWETH, simUSDC, bid[len(bid)-1][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, route, res.Gas)
	assert.Equal(t, SwapInfo{Routed: true, GasLimit: limit}, res.SwapInfo)
}

// A listing with a credit mode its front's config does not name is charged by its pool's lenders, as the pool answers
// them in the head read: the ones of its own two tokens a route can draw on (live, not fenced, not in bad debt), each by
// its kind's row. The least route is charged and the most
// limit carried, since the front's plan does not say which lender the pool draws on. Where one of them was never
// measured, or the pool's answers are not whole, it is quoted inside the custody alone. A route no row holds (credit
// mode 3, an asset-module pair, a pair past the hook pair, a version with no row) leaves it idle, as before.
func TestAnUnnamedCreditListingIsChargedByItsPoolsLenders(t *testing.T) {
	venus, aave, moolah := fakeLender{0, 1, 2}, fakeLender{0, 1, 16}, fakeLender{0, 1, 3}
	as := func(*fakeChain) {}
	answer := func(view string, ret []byte) func(*fakeChain) {
		return func(c *fakeChain) { c.poolAnswer(testPoolA, view, ret) }
	}
	count, whole := packOut(fakePoolABI, "venueCount", big.NewInt(1)), venus.info()
	wide := slices.Clone(whole)
	wide[2*32+30] = 1 // the collateral's index, a byte, with a bit above it
	flagged := func(l fakeLender, flags byte) []byte {
		ret := l.info()
		ret[5*32+31] = flags
		return ret
	}
	longer := func(ret []byte) []byte { return append(slices.Clone(ret), make([]byte, 32)...) }
	view := func(set func(*DoorView)) func(*fakeChain) { return func(c *fakeChain) { set(&c.listings[1].view) } }
	six := func(c *fakeChain) { c.poolCodeVersion = 6 }
	rows := []string{lenderRows}
	for _, c := range []struct {
		name                  string
		settings              []string
		lenders               []fakeLender
		set                   func(*fakeChain)
		custody, route, limit int64 // route 0: inside the custody alone; custody 0: not quoted, and idle
	}{
		{"one lender", rows, []fakeLender{venus}, as, 131_000, 900_000, 1_600_000},
		{"one that takes the quote and lends the base", rows, []fakeLender{{1, 0, 2}}, as, 131_000, 900_000, 1_600_000},
		{"two", rows, []fakeLender{venus, aave}, as, 131_000, 700_000, 1_900_000},
		{"eight", rows, slices.Repeat([]fakeLender{venus}, 8), as, 131_000, 900_000, 1_600_000},
		{"another pair's beside it", rows, []fakeLender{{0, 2, 3}, venus, {2, 1, 3}}, as, 131_000, 900_000, 1_600_000},
		{"a retired one beside it", rows, []fakeLender{venus, moolah}, answer("venueInfo1", flagged(moolah, 0)), 131_000,
			900_000, 1_600_000},
		{"a fenced one beside it", rows, []fakeLender{venus, moolah}, answer("venueInfo1", flagged(moolah, 1|2)), 131_000,
			900_000, 1_600_000},
		{"one in bad debt beside it", rows, []fakeLender{venus, moolah}, answer("venueInfo1", flagged(moolah, 1|64)),
			131_000, 900_000, 1_600_000},
		{"a fenced one with a cheaper route beside it", rows, []fakeLender{venus, aave},
			answer("venueInfo1", flagged(aave, 1|2)), 131_000, 900_000, 1_600_000},
		{"credit mode 1", rows, []fakeLender{venus}, view(func(v *DoorView) { v.CreditMode = 1 }), 131_000, 900_000,
			1_600_000},
		{"approved hooks", []string{lenderRows, threeHooks}, []fakeLender{venus},
			func(c *fakeChain) { naming(c, hookOne, hookTwo, hookThree) }, 202_000, 971_000, 1_671_000},
		{"a later version's rows", []string{`{"poolCodeVersions":[6],"creditGas":[{"poolCodeVersion":5,"lender":2,` +
			`"custody":1000,"route":2000,"routeLimit":3000},{"poolCodeVersion":6,"lender":2,"custody":151000,` +
			`"route":800000,"routeLimit":1200000}]}`}, []fakeLender{venus}, six, 151_000, 800_000, 1_200_000},

		{"one never measured", rows, []fakeLender{moolah}, as, 131_000, 0, 0},
		{"one of two never measured", rows, []fakeLender{venus, moolah}, as, 131_000, 0, 0},
		{"another pair's alone", rows, []fakeLender{{0, 2, 2}}, as, 131_000, 0, 0},
		{"none", rows, nil, as, 131_000, 0, 0},
		{"a fenced one alone", rows, []fakeLender{venus}, answer("venueInfo0", flagged(venus, 1|2)), 131_000, 0, 0},
		{"nine", rows, slices.Repeat([]fakeLender{venus}, 9), as, 131_000, 0, 0},
		{"venueCount reverts", rows, []fakeLender{venus}, answer("venueCount", nil), 131_000, 0, 0},
		{"venueCount answers a word too many", rows, []fakeLender{venus}, answer("venueCount", longer(count)), 131_000, 0, 0},
		{"venueInfo reverts", rows, []fakeLender{venus, venus}, answer("venueInfo1", nil), 131_000, 0, 0},
		{"venueInfo answers a word short", rows, []fakeLender{venus}, answer("venueInfo0", whole[:9*32]), 131_000, 0, 0},
		{"venueInfo answers a word too many", rows, []fakeLender{venus}, answer("venueInfo0", longer(whole)), 131_000, 0, 0},
		{"venueInfo answers an index past a byte", rows, []fakeLender{venus}, answer("venueInfo0", wide), 131_000, 0, 0},

		{"credit mode 3", rows, []fakeLender{venus}, view(func(v *DoorView) { v.CreditMode = 3 }), 0, 0, 0},
		{"a pair past the hook pair", rows, []fakeLender{{0, 2, 2}}, view(func(v *DoorView) { v.QuoteIndex = 2 }), 0, 0, 0},
		{"an asset-module pair", rows, []fakeLender{venus},
			view(func(v *DoorView) { v.PairWord = big.NewInt(1<<8 | 1<<pairAssetBit) }), 0, 0, 0},
		{"a version with no row", []string{lenderRows, `{"poolCodeVersions":[6]}`}, []fakeLender{venus}, six, 0, 0, 0},
		{"a hook its front does not approve", rows, []fakeLender{venus}, func(c *fakeChain) { naming(c, testHook) }, 0, 0, 0},
	} {
		for kind, rig := range hookRigs {
			t.Run(c.name+"/"+kind, func(t *testing.T) {
				r := rig(t, c.settings...)
				lentBy(r.chain, c.lenders...)
				c.set(r.chain)
				p := r.refresh(1)
				if c.custody == 0 {
					unserved(t, p, c.name)
					assert.True(t, extraOf(t, p).Idle)
					return
				}
				chargedByLender(t, p, c.custody, c.route, c.limit)
			})
		}
	}
}

// Two launched pools' lenders, word for word as the pools answered on forks: Ethereum's wstETH/WETH pool, which borrows
// WETH from Morpho Blue, and BNB Chain's USDC/USDT pool, which borrows either token from Venus. A call past the last
// lender reverted.
func TestLenderKindsOfLaunchedPools(t *testing.T) {
	answer := func(words ...string) (ret []byte) {
		for _, w := range words {
			ret = append(ret, common.LeftPadBytes(common.FromHex(w), 32)...)
		}
		return ret
	}
	views := func(answers ...[]byte) [][]byte { return append(answers, make([][]byte, 1+maxLenders-len(answers))...) }
	ethereum := views(answer("0x1"),
		answer("0xb33022b7b318dcd02e959d92f84a796bd2aad185", "0x0", "0x0", "0x1", "0x0", "0x5", "0x41000", "0x0",
			"0x4eee0f1dc808c0000", "0x0"))
	bnb := views(answer("0x2"),
		answer("0x16068d948cd3b3ad0c7cb8551baaa654f6648cc2", "0x0", "0x0", "0x1", "0x2", "0x5", "0x415fe", "0x0",
			"0xa968163f0a57b400000", "0x0"),
		answer("0x8153674858838f94d94df4766c7d37dbebfebffe", "0x1", "0x1", "0x0", "0x2", "0x5", "0x415fe", "0x0",
			"0xa968163f0a57b400000", "0x0"))
	assert.Equal(t, []uint8{lenderMorphoBlue}, lenderKinds(ethereum, 0, 1))
	assert.Equal(t, []uint8{lenderVenus, lenderVenus}, lenderKinds(bnb, 0, 1))
	assert.Empty(t, lenderKinds(bnb, 0, 2), "no lender of a pair the pool does not borrow for")
}

// Ethereum's pools on Morpho Blue are charged the built-in row, with no setting: a new one needs none. The config's row
// of a lender the table holds does not replace it, in part or whole.
func TestAPoolOnAMeasuredLenderNeedsNoSetting(t *testing.T) {
	for _, settings := range []string{`{}`,
		`{"creditGas":[{"poolCodeVersion":5,"lender":0,"custody":1000,"route":2000,"routeLimit":3000}]}`} {
		r := stateHookRig(t, settings)
		lentBy(r.chain, fakeLender{0, 1, 0})
		chargedByLender(t, r.refresh(1), 140_958, 498_340, 1_050_000)
	}
}

// A credit listing its front's config names is charged its own figures, whatever its pool's lenders and hooks are.
func TestANamedCreditListingIsNotChargedByItsLenders(t *testing.T) {
	r := stateHookRig(t, lenderRows, threeHooks, `{"listingGas":null,"creditListings":[{"listing":1,`+
		`"custodyBaseIn":171000,"custodyQuoteIn":166000,"routeBaseIn":610501,"routeQuoteIn":187000}]}`)
	lentBy(r.chain, fakeLender{0, 1, 2})
	naming(r.chain, hookOne)
	e := extraOf(t, r.refresh(1))
	require.NotNil(t, e.Credit)
	assert.Equal(t, [2][2]int64{{171_000, 610_501}, {166_000, 187_000}}, e.Credit.Gas)
	assert.Nil(t, e.Credit.Limit)
}

// A pool's owner can add a lender at any time, so every refresh asks the pool again.
func TestALenderAddedIsSeenAtTheNextRefresh(t *testing.T) {
	for kind, rig := range hookRigs {
		t.Run(kind, func(t *testing.T) {
			r := rig(t, lenderRows)
			lentBy(r.chain, fakeLender{0, 1, 2})
			chargedByLender(t, r.refresh(1), 131_000, 900_000, 1_600_000)
			lentBy(r.chain, fakeLender{0, 1, 2}, fakeLender{0, 1, 3})
			chargedByLender(t, r.refresh(1), 131_000, 0, 0)
		})
	}
}

// A credit listing charged by its lenders waits for its maker's update as any other: not idle where a version the front
// reads has a row, since the pool's own is not read until an answer covers it.
func TestACreditListingChargedByItsLendersWaitsForItsUpdate(t *testing.T) {
	for mode, idle := range map[uint8]bool{1: false, 2: false, 3: true} {
		chain := ethChain()
		lentBy(chain, fakeLender{0, 1, 0})
		chain.listings[1].view.CreditMode = mode
		n := builderNode(t, chain, 1234)
		st := newStateServer(t)
		st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{})
		cfg := ethConfig(st.URL)
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		assert.Zero(t, pointsOf(t, got), "credit mode %d", mode)
		assert.Equal(t, idle, extraOf(t, got).Idle, "credit mode %d", mode)
	}
}
