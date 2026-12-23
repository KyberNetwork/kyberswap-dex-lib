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

// lent checks p's state, a credit listing's of a pool that lentBy gave its lenders: quoted inside the custody, and
// where routed past it too, each size at its class's figure and with the gas limit a route fits.
func lent(t *testing.T, p entity.Pool, routed bool) {
	t.Helper()
	e := extraOf(t, p)
	require.NotNil(t, e.Credit)
	assert.False(t, e.Idle)
	assert.Equal(t, bothClasses, e.Credit.Gas)
	bid, from := e.Credit.Ladders[0], e.Credit.From[0]
	require.Positive(t, from, "sizes inside the custody")
	require.Equal(t, routed, from < len(bid), "routed sizes")
	require.NotEmpty(t, e.Credit.Ladders[1])

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	res, err := calc(sim, simWETH, simUSDC, bid[0][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, gasCustody, res.Gas)
	assert.Equal(t, SwapInfo{GasLimit: gasLimitRoute}, res.SwapInfo, "the front may route it as it lands")
	if !routed {
		return
	}
	res, err = calc(sim, simWETH, simUSDC, bid[len(bid)-1][0].ToBig(), nil)
	require.NoError(t, err)
	assert.Equal(t, gasRoute, res.Gas)
	assert.Equal(t, SwapInfo{Routed: true, GasLimit: gasLimitRoute}, res.SwapInfo)
}

// A listing with a credit mode is quoted by its pool's lenders, as the pool answers them in the head read, and a new
// one of any kind asks for no setting: its routed sizes stand where a route can draw on one (live, not fenced, not in
// bad debt) that takes one of the listing's two tokens and lends the other. A Moolah lender (kind 3) gives no loan
// under a least size, so where a route may draw on one, or where the pool's answers are not whole, the listing is
// quoted inside the custody alone. Credit mode 3 and an asset-module pair are not quoted, for a reason no new block
// lifts.
func TestACreditListingIsRoutedWhereItsPoolsLendersAreKnown(t *testing.T) {
	venus, aave, moolah := fakeLender{0, 1, 2}, fakeLender{0, 1, 16}, fakeLender{0, 1, lenderMoolah}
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
		unquoted = iota
		custody
		routed
	)
	for _, c := range []struct {
		name    string
		lenders []fakeLender
		set     func(*fakeChain)
		want    int
	}{
		{"one lender", []fakeLender{venus}, as, routed},
		{"one that takes the quote and lends the base", []fakeLender{{1, 0, 2}}, as, routed},
		{"two kinds", []fakeLender{venus, aave}, as, routed},
		{"a kind no pool has yet", []fakeLender{{0, 1, 200}}, as, routed},
		{"eight", slices.Repeat([]fakeLender{venus}, maxLenders), as, routed},
		{"another pair's beside it", []fakeLender{{0, 2, lenderMoolah}, venus, {2, 1, lenderMoolah}}, as, routed},
		{"a retired Moolah one beside it", []fakeLender{venus, moolah}, answer("venueInfo1", flagged(moolah, 0)), routed},
		{"a fenced Moolah one beside it", []fakeLender{venus, moolah}, answer("venueInfo1", flagged(moolah, 1|2)), routed},
		{"a Moolah one in bad debt beside it", []fakeLender{venus, moolah}, answer("venueInfo1", flagged(moolah, 1|64)),
			routed},
		{"credit mode 1", []fakeLender{venus}, view(func(v *DoorView) { v.CreditMode = 1 }), routed},
		{"a pair past the pool's first two tokens", []fakeLender{{0, 2, 2}}, view(func(v *DoorView) { v.QuoteIndex = 2 }),
			routed},

		{"Moolah alone", []fakeLender{moolah}, as, custody},
		{"Moolah beside another", []fakeLender{venus, moolah}, as, custody},
		{"another pair's alone", []fakeLender{{0, 2, 2}}, as, custody},
		{"none", nil, as, custody},
		{"a fenced one alone", []fakeLender{venus}, answer("venueInfo0", flagged(venus, 1|2)), custody},
		{"nine", slices.Repeat([]fakeLender{venus}, maxLenders+1), as, custody},
		{"venueCount reverts", []fakeLender{venus}, answer("venueCount", nil), custody},
		{"venueCount answers a word too many", []fakeLender{venus}, answer("venueCount", longer(count)), custody},
		{"venueInfo reverts", []fakeLender{venus, venus}, answer("venueInfo1", nil), custody},
		{"venueInfo answers a word short", []fakeLender{venus}, answer("venueInfo0", whole[:9*32]), custody},
		{"venueInfo answers a word too many", []fakeLender{venus}, answer("venueInfo0", longer(whole)), custody},
		{"venueInfo answers an index past a byte", []fakeLender{venus}, answer("venueInfo0", wide), custody},

		{"credit mode 3", []fakeLender{venus}, view(func(v *DoorView) { v.CreditMode = 3 }), unquoted},
		{"an asset-module pair", []fakeLender{venus},
			view(func(v *DoorView) { v.PairWord = big.NewInt(1<<8 | 1<<pairAssetBit) }), unquoted},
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
				lent(t, p, c.want == routed)
			})
		}
	}
}

// Two launched pools' lenders, word for word as the pools answered on forks: Ethereum's wstETH/WETH pool, which borrows
// WETH from Morpho Blue, and BNB Chain's USDC/USDT pool, which borrows either token from Venus. A call past the last
// lender reverted.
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
	assert.True(t, routable(ethereum, 0, 1))
	assert.True(t, routable(bnb, 0, 1))
	assert.False(t, routable(bnb, 0, 2), "no lender of a pair the pool does not borrow for")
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
		want   bool
	}{
		{"both may lend", lender(0, 0, 1, 2, live|lends), false},
		{"the second may not", lender(0, 0, 1, 2, live), true},
		{"one for each direction", lender(1, 1, 0, 2, live|lends), true},
		{"the second fenced", lender(0, 0, 1, 2, live|lends|fenced), true},
		{"the second retired", lender(0, 0, 1, 2, lends), true},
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
			lent(t, r.refresh(1), true)
			lentBy(r.chain, fakeLender{0, 1, 2}, fakeLender{0, 1, lenderMoolah})
			lent(t, r.refresh(1), false)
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
