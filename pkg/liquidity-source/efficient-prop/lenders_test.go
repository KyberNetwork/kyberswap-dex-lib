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
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// noLender is a lender kind that no pool has: lent then holds a listing quoted from its pool's own tokens alone.
const noLender uint8 = 255

// lent holds p's listing to its ladders, each class at what it costs on its chain through a lender of kind, and every
// size to limit.
func lent(t *testing.T, p entity.Pool, kind uint8, limit int64) {
	t.Helper()
	e := extraOf(t, p)
	require.NotNil(t, e.Credit)
	assert.False(t, e.Idle)
	want := bothClasses(e, kind)
	if kind == noLender {
		want[0][1], want[1][1] = 0, 0
	}
	assert.Equal(t, want, e.Credit.Gas)
	bid, from := e.Credit.Ladders[0], e.Credit.From[0]
	require.Positive(t, from, "sizes inside the custody")
	require.Equal(t, kind != noLender, from < len(bid), "routed sizes")
	require.NotEmpty(t, e.Credit.Ladders[1])

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	res, err := calc(sim, simWETH, simUSDC, bid[0][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, want[0][0], res.Gas)
	assert.Equal(t, SwapInfo{GasLimit: limit + e.LimitOver}, res.SwapInfo, "the front may route it as it lands")
	if kind == noLender {
		return
	}
	res, err = calc(sim, simWETH, simUSDC, bid[len(bid)-1][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, want[0][1], res.Gas)
	assert.Equal(t, SwapInfo{Routed: true, GasLimit: limit + e.LimitOver}, res.SwapInfo)
}

// routable is defaultStepGasTable's gas of a route at a pool without swapSteps.
func routable(views [][]byte, base, quote uint8) int64 {
	gas, _, _ := defaultStepGasTable.routable(views, base, quote)
	return gas
}

// routableLenders is defaultStepGasTable's gas and kinds.
func routableLenders(views [][]byte, in, out uint8, steps *stepRead, dir int) (int64, []uint8) {
	gas, kinds, _ := defaultStepGasTable.routableLenders(views, in, out, steps, dir)
	return gas, kinds
}

// A listing with a credit mode is quoted by its pool's lenders, as the pool answers them in the head read, and a new
// one of any kind asks for no setting: its routed sizes stand where a route can draw on one (live, not fenced, not in
// bad debt) that takes one of the listing's two tokens and lends the other. They are charged by the lender's kind, one
// that isn't known as the dearest, and by the dearest where the front picks between several. A Moolah lender (kind
// 3) gives no loan under a least size, and these pools answer no swapSteps to refuse one: where a route may draw on
// one, or where the pool's answers are not whole, the listing is quoted inside the custody alone. A tokenized stock's
// pair (its pair word's bit 15) is quoted as any other. Credit mode 3 is not, for a reason no new block lifts.
func TestACreditListingIsRoutedWhereItsPoolsLendersAreKnown(t *testing.T) {
	test.SkipCI(t)
	morpho, venus, moolah := fakeLender{0, 1, 0}, fakeLender{0, 1, 2}, fakeLender{0, 1, lenderMoolah}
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
	const (
		unquoted  uint8 = 254
		custody   uint8 = noLender
		byDefault uint8 = lenderMorphoBlue
		byVenus   uint8 = lenderVenus
		byOther   uint8 = 40
	)
	for _, c := range []struct {
		name    string
		lenders []fakeLender
		set     func(*fakeChain)
		want    uint8 // the lender kind a route is charged for
		limit   int64 // 0: that kind's
	}{
		{"Venus", []fakeLender{venus}, as, byVenus, 0},
		{"Morpho Blue", []fakeLender{morpho}, as, byDefault, 0},
		{"both", []fakeLender{venus, morpho}, as, byVenus, gasLimitMax + 1_370_000 + gasLimitSecond},
		{"two at Morpho Blue, neither of which lends", []fakeLender{morpho, morpho}, as, byDefault,
			twoAtMorpho + 165_000 + gasLimitSecond},
		{"a kind nobody knows", []fakeLender{{0, 1, 40}}, as, byOther, 0},
		{"a fenced Venus beside Morpho Blue", []fakeLender{venus, morpho}, answer("venueInfo0", flagged(venus, 1|2)),
			byDefault, twoAtMorpho + 1_370_000 + gasLimitSecond},
		{"a retired Morpho Blue beside Venus", []fakeLender{venus, morpho}, answer("venueInfo1", flagged(morpho, 0)),
			byVenus, 0},
		{"one that takes the quote and lends the base", []fakeLender{{1, 0, 2}}, as, byVenus, 0},
		{"Morpho Blue and Aave V3", []fakeLender{morpho, {0, 1, lenderAaveV3}}, as, lenderAaveV3,
			twoAtAave + 600_000 + gasLimitSecond},
		{"nine", slices.Repeat([]fakeLender{venus}, 9), as, byVenus,
			gasLimitMax + 8*1_370_000 + gasLimitSecond},
		{"as many as a pool can have, the last the pair's own", append(slices.Repeat([]fakeLender{{0, 2, 2}}, 63), morpho),
			as, byDefault, 0},
		{"another pair's beside it", []fakeLender{{0, 2, lenderMoolah}, venus, {2, 1, 0}}, as, byVenus, 0},
		{"a retired Moolah one beside it", []fakeLender{venus, moolah}, answer("venueInfo1", flagged(moolah, 0)), byVenus, 0},
		{"a fenced Moolah one beside it", []fakeLender{venus, moolah}, answer("venueInfo1", flagged(moolah, 1|2)),
			byVenus, gasLimitMax + 1_370_000 + gasLimitSecond},
		{"a Moolah one in bad debt beside it", []fakeLender{venus, moolah}, answer("venueInfo1", flagged(moolah, 1|64)),
			byVenus, gasLimitMax + 1_370_000 + gasLimitSecond},
		{"credit mode 1", []fakeLender{venus}, view(func(v *DoorView) { v.CreditMode = 1 }), byVenus, 0},
		{"a pair past the pool's first two tokens", []fakeLender{{0, 2, 2}}, view(func(v *DoorView) { v.QuoteIndex = 2 }),
			byVenus, 0},
		{"an asset-module pair", []fakeLender{venus},
			view(func(v *DoorView) { v.PairWord = big.NewInt(1<<8 | 1<<15) }), byVenus, 0},

		{"Moolah alone", []fakeLender{moolah}, as, custody, gasLimitMax},
		{"Moolah beside another", []fakeLender{venus, moolah}, as, custody, gasLimitMax + 1_370_000 + gasLimitSecond},
		{"another pair's alone", []fakeLender{{0, 2, 2}}, as, custody, gasLimitOwn},
		{"none", nil, as, custody, gasLimitOwn},
		{"a fenced one alone", []fakeLender{venus}, answer("venueInfo0", flagged(venus, 1|2)), custody,
			gasLimitOwn + 1_370_000},
		{"more than a pool can have", slices.Repeat([]fakeLender{venus}, 65), as, custody, gasLimitMax},
		{"venueCount reverts", []fakeLender{venus}, answer("venueCount", nil), custody, gasLimitMax},
		{"venueCount answers a word too many", []fakeLender{venus}, answer("venueCount", longer(count)), custody, gasLimitMax},
		{"venueInfo reverts", []fakeLender{venus, venus}, answer("venueInfo1", nil), custody,
			gasLimitMax + 1_370_000},
		{"venueInfo answers a word short", []fakeLender{venus}, answer("venueInfo0", whole[:9*32]), custody,
			gasLimitMax + 1_370_000},
		{"venueInfo answers a word too many", []fakeLender{venus}, answer("venueInfo0", longer(whole)), custody,
			gasLimitMax + 1_370_000},
		{"venueInfo answers an index past a byte", []fakeLender{venus}, answer("venueInfo0", wide), custody,
			gasLimitMax + 1_370_000},

		{"credit mode 3", []fakeLender{venus}, view(func(v *DoorView) { v.CreditMode = 3 }), unquoted, 0},
	} {
		for kind, rig := range hookRigs {
			t.Run(c.name+"/"+kind, func(t *testing.T) {
				r := rig(t)
				lentBy(r.chain, c.lenders...)
				c.set(r.chain)
				p := r.refresh(1)
				if c.want == unquoted {
					unserved(t, p, c.name)
					assert.True(t, extraOf(t, p).Idle)
					return
				}
				if c.limit == 0 {
					c.limit = gasLimitOf([]uint8{c.want}, true)
				}
				lent(t, p, c.want, c.limit)
			})
		}
	}
}

// Two launched pools' lenders, word for word as the pools answered on forks: Ethereum's wstETH/WETH pool, which borrows
// WETH from Morpho Blue, and BNB Chain's USDC/USDT pool, which borrows either token from Venus. A call past the last
// lender reverted. The first is charged the default figure and the second Venus's.
func TestLendersOfLaunchedPools(t *testing.T) {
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
	onEthereum, onBNB := stepGasOn(valueobject.ChainIDEthereum), stepGasOn(valueobject.ChainIDBSC)
	gas, kinds, _ := onEthereum.routable(ethereum, 0, 1)
	assert.Equal(t, int64(443_173), gas)
	assert.Equal(t, twoAtMorpho, gasLimitOf(kinds, true))
	gas, kinds, _ = onBNB.routable(bnb, 0, 1)
	assert.Equal(t, gasVenus, gas)
	assert.Equal(t, gasLimitMax, gasLimitOf(kinds, true))
	gas, kinds, _ = onBNB.routable(bnb, 0, 2)
	assert.Zero(t, gas, "no lender of a pair the pool does not borrow for")
	assert.Equal(t, gasLimitOwn, gasLimitOf(kinds, true))
}

// Where two lenders on one of the pool's pair ids may both give new loans, the front changes lender between two sizes it
// fills and refuses a stretch of them, which no sample shows: no routed size is quoted. One that may only be repaid
// beside it, or one for each direction, each on a pair id of its own, leaves the route quoted.
func TestTwoLendersThatMayLendOnOnePairIDAreNotRouted(t *testing.T) {
	const live, lends, fenced = 1 << 0, 1 << 2, 1 << 1
	lender := func(pairID, coll, debt, kind, flags uint8) []byte {
		return packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"), pairID, coll, debt, kind, flags,
			uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17))
	}
	morpho := lender(0, 0, 1, 0, live|lends)
	for _, c := range []struct {
		name   string
		second []byte
		want   int64
	}{
		{"both may lend", lender(0, 0, 1, 2, live|lends), 0},
		{"the second may not", lender(0, 0, 1, 2, live), gasVenus},
		{"one for each direction", lender(1, 1, 0, 2, live|lends), gasVenus},
		{"the second fenced", lender(0, 0, 1, 2, live|lends|fenced), gasRoute},
		{"the second retired", lender(0, 0, 1, 2, lends), gasRoute},
	} {
		count := packOut(fakePoolABI, "venueCount", big.NewInt(2))
		assert.Equal(t, c.want, routable([][]byte{count, morpho, c.second}, 0, 1), c.name)
		assert.Equal(t, c.want, routable([][]byte{count, c.second, morpho}, 0, 1), "%s, the other way round", c.name)
	}
}

// A pool's owner can add a lender at any time, so every refresh asks the pool again.
func TestALenderAddedIsSeenAtTheNextRefresh(t *testing.T) {
	for kind, rig := range hookRigs {
		t.Run(kind, func(t *testing.T) {
			r := rig(t)
			lentBy(r.chain, fakeLender{0, 1, 2})
			lent(t, r.refresh(1), lenderVenus, gasLimitMax)
			lentBy(r.chain, fakeLender{0, 1, 2}, fakeLender{0, 1, lenderMoolah})
			lent(t, r.refresh(1), noLender, gasLimitMax+readGasLimit(lenderVenus)+gasLimitSecond)
		})
	}
}

// A credit listing waits for its maker's update as any other: not idle, since its pool is not read until an answer
// covers it. One of credit mode 3 is, whatever its maker does.
func TestACreditListingWaitingForItsUpdateIsNotIdle(t *testing.T) {
	for mode, idle := range map[uint8]bool{1: false, 2: false, 3: true} {
		chain := creditChain()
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
