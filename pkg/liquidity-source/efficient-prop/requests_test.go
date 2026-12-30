package efficientprop

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// oneLender is one lender of Morpho Blue's for each direction.
var oneLender = []fakeLender{{0, 1, 0}, {1, 0, 0}}

// lending is trackedChain's listing with credit mode 2, whose pool pays inputs up to 2 WETH and 2,000 USDC itself and
// borrows for the rest at lenders. steps answers how it borrows for x in a block of second at.
func lending(lenders []fakeLender, steps func(dir int, x *big.Int, at uint64) *big.Int) *fakeChain {
	ch := trackedChain()
	lentBy(ch, lenders...)
	giveLoans(ch)
	l := ch.listings[1]
	l.route = [2]*fakeRoute{{custodyTo: 2e18}, {custodyTo: 2_000e6}}
	many := len(lenders) > 2
	ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, at, number uint64) (bool, *big.Int) {
		dir := 0
		if in == testUSDC {
			dir = 1
		}
		switch {
		case x.Sign() == 0:
			return true, capOnlyWord(many, false, 1)
		case !l.route[dir].routes(x, number):
			return true, ownCoinsWord(many, false, 1, stepPathCustody)
		}
		return true, steps(dir, x, at)
	}
	return ch
}

// giveLoans has each lender of ch's pool give new loans, where a fakeLender only takes paybacks.
func giveLoans(ch *fakeChain) {
	for id, l := range ch.lenders[testPoolA] {
		info := l.info()
		info[5*common.HashLength+31] = lenderOpen | lenderLends
		ch.poolAnswer(testPoolA, fmt.Sprintf("venueInfo%d", id), info)
	}
}

// oneLoan pays every size by a further loan at the first lender.
func oneLoan(int, *big.Int, uint64) *big.Int {
	return oneStepWord(false, false, 1, stepDesc{op: stepOpBorrowOwing, kind: lenderMorphoBlue})
}

// standRig refreshes listing 1 of a chain read at the head, by one tracker whose clock the test moves.
type standRig struct {
	t   *testing.T
	ch  *fakeChain
	n   *node
	tr  *PoolTracker
	now time.Time
	p   entity.Pool
}

func newStandRig(t *testing.T, ch *fakeChain, n *node) *standRig {
	t.Helper()
	r := &standRig{t: t, ch: ch, n: n, now: time.Now(), p: listed(t, n)}
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	tr.now = func() time.Time { return r.now }
	r.tr = tr
	return r
}

// refresh answers the state after the next refresh, that much later, and what it asked of the node.
func (r *standRig) refresh(later time.Duration) (Extra, []sent, int) {
	r.t.Helper()
	r.now = r.now.Add(later)
	from, trips := len(r.n.calls()), r.n.callTrips()
	p, err := r.tr.GetNewPoolState(context.Background(), r.p, pool.GetNewPoolStateParams{})
	require.NoError(r.t, err)
	r.p = p
	return extraOf(r.t, p), r.n.calls()[from:], r.n.callTrips() - trips
}

// A listing on a front read at the head is read in two requests from its second refresh on: the head, then its sizes with
// every moment of its window beside them. One that reads a price print takes four, and its sources' entries are read from
// storage until they have stood for half an hour.
func TestTheRequestsOfARefreshAtTheHead(t *testing.T) {
	plain := trackedChain()
	r := newStandRig(t, plain, plain.node(t, 900))
	r.refresh(0)
	for range 3 {
		_, _, trips := r.refresh(time.Second)
		assert.Equal(t, 2, trips)
	}
	assert.Zero(t, r.n.requestCounts()["eth_getStorageAt"], "every word of the front in the head read")

	ch, n := printListing(t, 0, 8_000)
	p := newStandRig(t, ch, n)
	p.refresh(0)
	reads := func() int { return p.n.requestCounts()["eth_getStorageAt"] }
	was := reads()
	require.Positive(t, was)
	e, _, trips := p.refresh(time.Second)
	require.NotEmpty(t, e.Ladders[0])
	assert.Equal(t, 4, trips)
	assert.Greater(t, reads(), was)
	p.refresh(entrySettled)
	was = reads()
	e, _, _ = p.refresh(time.Second)
	assert.NotEmpty(t, e.Ladders[0])
	assert.Equal(t, was, reads(), "an entry that has stood is kept")
}

// A pool is asked for the lenders that it has and one more, so one added since the last refresh is read in the next.
func TestAHeadReadAsksForThePoolsLenders(t *testing.T) {
	ch := lending(oneLender, oneLoan)
	r := newStandRig(t, ch, ch.node(t, 900))
	refresh := func() (Extra, int) {
		e, calls, _ := r.refresh(time.Second)
		return e, len(slices.DeleteFunc(slices.Clone(calls), func(c sent) bool {
			return len(c.data) < 4 || !bytes.Equal(c.data[:4], poolABI.Methods["venueInfo"].ID)
		}))
	}
	_, all := refresh()
	assert.Equal(t, maxLenders, all, "all that it can have at first")
	was, asked := refresh()
	assert.Equal(t, 3, asked)
	r.n.mu.Lock()
	lentBy(ch, append(slices.Clone(oneLender), fakeLender{0, 1, lenderVenus})...)
	giveLoans(ch)
	r.n.mu.Unlock()
	now, asked := refresh()
	assert.Equal(t, 3, asked, "the third at once")
	assert.Greater(t, now.Credit.Limit[0], was.Credit.Limit[0], "and what it can take is in the limit")
	_, asked = refresh()
	assert.Equal(t, 4, asked)
}

func bigOf(s string) *big.Int {
	x, _ := new(big.Int).SetString(s, 10)
	return x
}
