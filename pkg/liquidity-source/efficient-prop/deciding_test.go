package efficientprop

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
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
	// quiet is whether nothing moves in what the head answers. Else the maker writes the same price anew before each refresh.
	quiet bool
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

// last is the state that the last refresh wrote.
func (r *standRig) last() Extra { return extraOf(r.t, r.p) }

// refresh answers the state after the next refresh, that much later, and what it asked of the node.
func (r *standRig) refresh(later time.Duration) (Extra, []sent, int) {
	r.t.Helper()
	r.now = r.now.Add(later)
	if !r.quiet {
		r.n.mu.Lock()
		w, l := new(big.Int), r.ch.listings[1]
		if l.view.Word != nil {
			w.Set(l.view.Word)
		}
		l.view.Word = w.SetBit(w, 200, w.Bit(200)^1)
		r.n.mu.Unlock()
	}
	from, trips := len(r.n.calls()), r.n.callTrips()
	p, err := r.tr.GetNewPoolState(context.Background(), r.p, pool.GetNewPoolStateParams{})
	require.NoError(r.t, err)
	r.p = p
	return extraOf(r.t, p), r.n.calls()[from:], r.n.callTrips() - trips
}

// asked counts the calls of method with an amount, in the head's block and at later moments.
func asked(n *node, calls []sent, selector string) (head, later int) {
	for _, c := range calls {
		if len(c.data) < 100 || hexutil.Encode(c.data[:4]) != selector || new(big.Int).SetBytes(c.data[68:100]).Sign() == 0 {
			continue
		}
		if c.at == n.time {
			head++
		} else {
			later++
		}
	}
	return head, later
}

var doorQuote = hexutil.Encode(doorABI.Methods["quote"].ID)

// lentCase is a case of testdata/deciding.json: a pool, its lenders, and how it pays a swap of either token by size, in
// states that follow each other.
type lentCase struct {
	Name    string
	Lenders []struct{ Pair, In, Out, Kind, Flags uint8 }
	States  []lentState
}

type lentState struct {
	Own   [2]string
	Now   [2][][2]string
	Later *[2][][2]string
	Flags []uint8
}

// paid is how the state pays an input past the pool's own tokens: "none", which the door refuses, "read", which are its
// own tokens behind a lender's read, or its steps.
func (s *lentState) paid(dir int, x *big.Int, later bool) string {
	runs := s.Now
	if later && s.Later != nil {
		runs = *s.Later
	}
	for _, run := range runs[dir] {
		if run[0] == "" || x.Cmp(bigOf(run[0])) <= 0 {
			return run[1]
		}
	}
	return "none"
}

func bigOf(s string) *big.Int {
	x, _ := new(big.Int).SetString(s, 10)
	return x
}

// rig is the case's listing under a tracker of its own, and state moves it to its k-th state.
func (c lentCase) rig(t *testing.T) (r *standRig, state func(k int)) {
	ch := trackedChain()
	flag := func(id int, flags uint8) {
		l := c.Lenders[id]
		ch.poolAnswer(testPoolA, fmt.Sprintf("venueInfo%d", id), packOut(fakePoolABI, "venueInfo", common.HexToAddress("0xacc0"),
			l.Pair, l.In, l.Out, l.Kind, flags, uint32(7), uint8(0), big.NewInt(1e18), uint64(9e17)))
	}
	lenders := make([]fakeLender, len(c.Lenders))
	lending := map[uint8]int{}
	many := false
	for id, l := range c.Lenders {
		lenders[id] = fakeLender{l.In, l.Out, l.Kind}
		flag(id, l.Flags)
		if l.Flags&lenderShut == lenderOpen && l.Flags&lenderLends != 0 {
			lending[l.Pair]++
			many = many || lending[l.Pair] > 1
		}
	}
	lentBy(ch, lenders...)
	now := &c.States[0]
	n := ch.node(t, 900)
	l := ch.listings[1]
	for dir := range 2 {
		l.route[dir] = &fakeRoute{refuses: func(x *big.Int, at uint64) bool { return strings.HasPrefix(now.paid(dir, x, at > n.time), "none") }}
	}
	ch.swapStepsAt = func(_ common.Address, in, _ common.Address, x *big.Int, at, number uint64) (bool, *big.Int) {
		dir := 0
		if in == testUSDC {
			dir = 1
		}
		if x.Sign() == 0 {
			return true, capOnlyWord(many, true, 2)
		}
		if !l.route[dir].routes(x, number) {
			return true, ownCoinsWord(many, true, 2, stepPathCustody)
		}
		var steps []stepDesc
		paid := now.paid(dir, x, at > n.time)
		if paid == "read" {
			return true, ownCoinsWord(many, true, 2, stepPathOwnSwapRead)
		}
		for _, step := range strings.Fields(paid) {
			var s stepDesc
			if _, err := fmt.Sscanf(step, "%d:%d:%d", &s.op, &s.kind, &s.venueID); err == nil {
				steps = append(steps, s)
			}
		}
		switch len(steps) {
		case 1:
			return true, oneStepWord(many, true, 2, steps[0])
		case 2:
			return true, twoStepWord(many, true, 2, steps[0], steps[1], big.NewInt(1))
		}
		return false, nil
	}
	r = newStandRig(t, ch, n)
	state = func(k int) {
		n.mu.Lock()
		defer n.mu.Unlock()
		now = &c.States[k]
		for id, flags := range now.Flags {
			flag(id, flags)
		}
		for dir, own := range now.Own {
			l.route[dir].custodyTo = bigOf(own).Int64()
		}
		// what its own tokens pay, at about 3,000 token 1 for one of token 0
		ch.balances[[2]common.Address{testUSDC, testPoolA}] = new(big.Int).Quo(bigOf(now.Own[0]), big.NewInt(330_000_000))
		ch.balances[[2]common.Address{testWETH, testPoolA}] = new(big.Int).Mul(bigOf(now.Own[1]), big.NewInt(340_000_000))
	}
	state(0)
	return r, state
}

func readLentCases(t *testing.T) []lentCase {
	b, err := os.ReadFile("testdata/deciding.json")
	require.NoError(t, err)
	var cases struct{ Cases []lentCase }
	require.NoError(t, json.Unmarshal(b, &cases))
	require.NotEmpty(t, cases.Cases)
	return cases.Cases
}

// The state a refresh writes from the few sizes that answer for the others is the one it writes from every size at
// every moment, also in the first refresh a second after the pool moved. A pool with a safety hook is read the second
// way, and the hook changes nothing else but the gas limit. A state that stands while the head answers the same was drawn
// once less than the one read beside it, so its gaps can be the wider ones: from then on each has to hold every size of the
// other (holds).
func TestFewSizesGiveTheStateOfAllSizes(t *testing.T) {
	test.SkipCI(t) // minutes under -race
	for k, c := range slices.Repeat(readLentCases(t), 2) {
		quiet := k%2 == 1
		t.Run(fmt.Sprintf("%s, quiet %t", c.Name, quiet), func(t *testing.T) {
			var few, all *standRig
			var setFew, setAll func(int)
			inOneSecond(func() {
				few, setFew = c.rig(t)
				all, setAll = c.rig(t)
			})
			all.ch.poolAnswer(testPoolA, "safetyHooks", packOut(fakePoolABI, "safetyHooks", []common.Address{testHook}))
			few.quiet, all.quiet = quiet, quiet
			alike := true
			for k := range c.States {
				setFew(k)
				setAll(k)
				for i := range settled {
					got, less, _ := few.refresh(time.Second)
					want, more, _ := all.refresh(time.Second)
					msg := fmt.Sprintf("state %d, refresh %d", k, i)
					alike = alike && (!quiet || got.FullAt == 0 || got.FullAt == few.now.Unix())
					if alike {
						sameLent(t, want, got, msg)
					} else {
						require.Equal(t, want.ValidUntil, got.ValidUntil, msg)
						holds(t, want.Credit, got.Credit, msg)
						holds(t, got.Credit, want.Credit, msg)
					}
					for dir, l := range got.Credit.Ladders {
						for _, point := range l[got.Credit.From[dir]:] {
							x := point[0].ToBig()
							now, then := c.States[k].paid(dir, x, false), c.States[k].paid(dir, x, true)
							at := fmt.Sprintf("%s: direction %d, %s: %s, then %s", msg, dir, x, now, then)
							require.NotContains(t, now+then, "none", at)
							require.Equal(t, lenderOf.ReplaceAllString(now, ""), lenderOf.ReplaceAllString(then, ""), at)
						}
					}
					if k == 0 && i == settled-1 {
						require.NotEmpty(t, got.Credit.Ladders[0])
						at, after := asked(few.n, less, doorQuote)
						was, wasAfter := asked(all.n, more, doorQuote)
						if got.FullAt != few.now.Unix() && got.FullAt != 0 {
							assert.Less(t, at*3, was*2, "few at the block")
						} else {
							assert.Equal(t, was, at, "every size at the block")
						}
						if c.States[k].Later == nil && c.Lenders[0].Kind != lenderMoolah {
							assert.Less(t, after*2, wasAfter, "and few at a later moment")
						}
					}
				}
			}
		})
	}
}

// lenderOf is the place of the lender in a step of a lentState, behind its operation and kind, which its charge goes by.
var lenderOf = regexp.MustCompile(`:[0-9]+\b( |$)`)

// inOneSecond builds until no second ends meanwhile, so that what it builds reads one clock.
func inOneSecond(build func()) {
	for from := int64(0); from != time.Now().Unix(); {
		from = time.Now().Unix()
		build()
	}
}

func sameLent(t *testing.T, want, got Extra, msg string) {
	t.Helper()
	require.NotNil(t, want.Credit)
	require.NotNil(t, got.Credit)
	got.Credit.Limit, want.Credit.Limit = nil, nil
	require.Equal(t, want.Credit, got.Credit, msg)
	require.Equal(t, want.ValidUntil, got.ValidUntil, msg)
}

// holds is whether every size of b's ladders stands in a's: at the same output and charge where a names it, between two
// of a's at one charge at that charge, in one of a's gaps at the charge of either end, and nowhere past a's top by more
// than the 1/256 that a top is known to. And a quotes nothing across a gap of b's: each lies over one of its own.
func holds(t *testing.T, a, b *Credit, msg string) {
	t.Helper()
	for dir, l := range a.Ladders {
		require.Equal(t, len(l) == 0, len(b.Ladders[dir]) == 0, msg)
		for i, point := range b.Ladders[dir] {
			at := fmt.Sprintf("%s: direction %d, %s", msg, dir, point[0])
			require.True(t, i == 0 || !b.gapAt(dir, i) || slices.ContainsFunc(a.gaps(dir), func(g [2]Point) bool {
				return g[0][0].Lt(point[0]) && b.Ladders[dir][i-1][0].Lt(g[1][0])
			}), "%s: the gap under it", at)
			k := slices.IndexFunc(l, func(p Point) bool { return !p[0].Lt(point[0]) })
			switch charge := b.gasAt(dir, i); {
			case k < 0:
				top := l[len(l)-1][0].ToBig()
				require.True(t, within(point[0].ToBig(), top, 8), at)
				require.Equal(t, a.gasAt(dir, len(l)-1), charge, at)
			case l[k][0].Eq(point[0]):
				require.Equal(t, l[k][1], point[1], at)
				require.Equal(t, a.gasAt(dir, k), charge, at)
			case k == 0 || !a.runBegins(dir, k):
				require.Equal(t, a.gasAt(dir, k), charge, at)
			default:
				require.Contains(t, []int64{a.gasAt(dir, k-1), a.gasAt(dir, k)}, charge, at)
			}
		}
	}
}

// gaps are the two points around each stretch of direction dir's ladder that isn't quoted.
func (c *Credit) gaps(dir int) (gaps [][2]Point) {
	for k := 1; k < len(c.Ladders[dir]); k++ {
		if c.gapAt(dir, k) {
			gaps = append(gaps, [2]Point{c.Ladders[dir][k-1], c.Ladders[dir][k]})
		}
	}
	return gaps
}

// The same where the front pays something else: less later, or an end of the pool's own tokens that another block has
// elsewhere, or the door less than its plan names, at every size that the pool lends for.
func TestFewSizesGiveTheStateOfAllSizesWhereTheFrontMoves(t *testing.T) {
	test.SkipCI(t)
	for name, move := range map[string]func(*fakeListing){
		"less is paid later":              func(l *fakeListing) { l.decayPpmPerS = 40 },
		"the end of its own tokens moves": func(l *fakeListing) { l.route[0].laterAt, l.route[0].laterTo = 901, 22e17 },
		"the plan names more":             func(l *fakeListing) { l.route[0].planOver = true },
	} {
		var few, all *standRig
		inOneSecond(func() {
			rig := func() *standRig { ch := lending(oneLender, oneLoan); return newStandRig(t, ch, ch.node(t, 900)) }
			few, all = rig(), rig()
			all.now = few.now
			all.ch.listings[1].view.Word = few.ch.listings[1].view.Word
			all.ch.poolAnswer(testPoolA, "safetyHooks", packOut(fakePoolABI, "safetyHooks", []common.Address{testHook}))
		})
		for k := range 2 * settled {
			if k == settled {
				require.NotZero(t, few.last().FullAt, "%s: it stands", name)
				for _, r := range []*standRig{few, all} {
					r.n.mu.Lock()
					move(r.ch.listings[1])
					r.n.mu.Unlock()
				}
			}
			got, _, _ := few.refresh(time.Second)
			want, _, _ := all.refresh(time.Second)
			sameLent(t, want, got, fmt.Sprintf("%s, refresh %d", name, k))
		}
	}
}

// Once a refresh finds nothing that the one before it didn't hold, the next ones ask the ends of the ladders' runs alone,
// for as long as the head answers the same: ten seconds, and then every size again. The state stays the same but for its
// time.
func TestAListingThatStandsIsReadAtTheEndsOfItsRuns(t *testing.T) {
	ch := lending(oneLender, oneLoan)
	r := newStandRig(t, ch, ch.node(t, 900))
	r.quiet = true
	var last Extra
	for range settled {
		last, _, _ = r.refresh(time.Second)
	}
	require.NotEmpty(t, last.Head)
	full := func(calls []sent) bool {
		head, _ := asked(r.n, calls, doorQuote)
		return head > len(last.Credit.Ladders[0])
	}
	whole, since := 0, last.FullAt
	for k := range 25 {
		e, calls, trips := r.refresh(time.Second)
		assert.Equal(t, r.now.Unix(), e.ReadAt)
		assert.Equal(t, 2, trips, "refresh %d", k)
		quotes, _ := asked(r.n, calls, doorQuote)
		plans, _ := asked(r.n, calls, planSelector)
		assert.Equal(t, quotes, plans, "refresh %d", k)
		if full(calls) {
			whole++
			assert.GreaterOrEqual(t, r.now.Unix()-since, int64(10), "refresh %d", k)
			last, since = e, r.now.Unix()
		}
		assert.Equal(t, last.Credit, e.Credit, "refresh %d", k)
		assert.Equal(t, since, e.FullAt)
	}
	assert.Equal(t, 2, whole)
	_, calls, _ := r.refresh(time.Second)
	require.False(t, full(calls))
	_, calls, _ = r.refresh(-time.Minute)
	assert.True(t, full(calls), "a state that a clock ahead of this one wrote")
}

// A listing that stood since a refresh of few quotes is read at the ends alone too, and not only one that stood since
// every size was asked.
func TestAListingThatStandsBehindFewQuotesIsReadAtTheEndsOfItsRuns(t *testing.T) {
	ch := lending(oneLender, oneLoan)
	r := newStandRig(t, ch, ch.node(t, 900))
	for k := 0; k < settled || r.last().FullAt != r.now.Unix(); k++ {
		r.refresh(time.Second)
	}
	for k := range 8 {
		r.quiet = k%2 == 1
		_, calls, _ := r.refresh(time.Second)
		quotes, _ := asked(r.n, calls, doorQuote)
		plans, _ := asked(r.n, calls, planSelector)
		if r.quiet {
			assert.Equal(t, quotes, plans, "refresh %d", k)
			assert.Less(t, plans, 20, "refresh %d", k)
		} else {
			assert.Greater(t, plans, 20, "refresh %d", k)
		}
	}
}

// The sum tells answers apart that hold the same bytes in all.
func TestSumOf(t *testing.T) {
	seen := map[string]int{}
	for k, answers := range [][][]byte{{{1, 2}, {3}}, {{1}, {2, 3}}, {{1, 2, 3}}, {{1, 2, 3}, {}}, {{1, 2, 3}, nil}} {
		sum := sumOf(answers)
		assert.Equal(t, sum, sumOf(answers))
		assert.NotContains(t, seen, sum, "answers %d", k)
		seen[sum] = k
	}
}

// Where one lender of a kind takes a payback up to a size and another one from there on, the end of that run doesn't show
// in the ladders, so few quotes can't answer for all: every size is asked where the head moved. Where it didn't, the ends
// of the ladders' runs are asked alone all the same.
func TestARunWhoseEndDoesNotShowIsAskedWhole(t *testing.T) {
	c := lentCase{States: []lentState{{Own: [2]string{"2000000000000000000", "2000000000"},
		Now: [2][][2]string{{{"4300000000000000000", "1:0:0"}, {"", "1:0:1"}}, nil}}}}
	require.NoError(t, json.Unmarshal([]byte(`[{"pair": 0, "in": 0, "out": 1, "kind": 0, "flags": 1},
		{"pair": 0, "in": 0, "out": 1, "kind": 0, "flags": 5}]`), &c.Lenders))
	r, _ := c.rig(t)
	for k := range 2 * settled {
		r.quiet = k%4 == 3
		e, calls, _ := r.refresh(time.Second)
		if k < settled {
			continue
		}
		require.NotEmpty(t, e.Credit.Ladders[0])
		quotes, _ := asked(r.n, calls, doorQuote)
		plans, _ := asked(r.n, calls, planSelector)
		assert.Equal(t, quotes, plans, "refresh %d", k)
		assert.False(t, e.Few, "refresh %d", k)
		assert.Equal(t, r.quiet, quotes < 20, "refresh %d: %d", k, quotes)
		assert.Equal(t, r.quiet, e.FullAt != r.now.Unix(), "refresh %d", k)
	}
}

// Once a refresh finds nothing that the one before it didn't hold, the next ones ask the door at the ends of the
// ladders' runs and the next size past each top alone: for ten seconds, and then at every size again. The plan is asked
// of every size all along.
func TestTheDoorIsAskedAtTheEndsOfTheRuns(t *testing.T) {
	ch := lending(oneLender, oneLoan)
	ch.listings[1].settings = shl(1|6<<18, 160) // the least that its door fills, 1 USDC
	r := newStandRig(t, ch, ch.node(t, 900))
	for range settled {
		r.refresh(time.Second)
	}
	whole, since := 0, r.last().FullAt
	require.NotZero(t, since)
	refresh := func(later time.Duration) bool {
		t.Helper()
		e, calls, trips := r.refresh(later)
		assert.Equal(t, 2, trips)
		assert.NotEmpty(t, e.Credit.Ladders[0])
		quotes, _ := asked(r.n, calls, doorQuote)
		plans, _ := asked(r.n, calls, planSelector)
		if quotes < plans {
			assert.Less(t, quotes, 20, "of %d", plans)
			assert.Equal(t, since, e.FullAt)
			return false
		}
		since = r.now.Unix()
		assert.Equal(t, since, e.FullAt)
		return true
	}
	for range 25 {
		was := since
		if refresh(time.Second) {
			whole++
			assert.Equal(t, int64(10), since-was)
		}
	}
	assert.Equal(t, 2, whole)
	assert.False(t, refresh(time.Second))
	assert.True(t, refresh(-time.Minute), "a state that a clock ahead of this one wrote")
}

// On Ethereum and BNB Chain the head read asks ahead what the next refresh will: few sizes while they stand, and every
// one when that is due. So a refresh under a new word makes one read, and its state is the one of a tracker that asked
// nothing ahead.
func TestTheSizesThatDecideAreAskedAhead(t *testing.T) {
	ch := asOnEthereum(lending(oneLender, oneLoan))
	ch.listings[1].settings = shl(1|6<<18, 160)
	n := builderNode(t, ch, 1234)
	st := newStateServer(t)
	slot, cfg := slotAfter(n.time), ethConfig(st.URL)
	r := &standRig{t: t, ch: ch, n: n, tr: ethTracker(t, n, cfg, time.Now()), now: time.Now(), p: ethListed(t, n, cfg)}
	r.tr.now = func() time.Time { return r.now }
	var whole, few int
	for k := range settled + 27 {
		w := deskSlot0(1235, false)
		st.set(slot, 1235, map[common.Address]*big.Int{testCellA: w.SetBit(w, 100+k, 1)})
		was := r.p
		e, calls, trips := r.refresh(time.Second)
		fresh := *r
		fresh.p, fresh.now, fresh.tr = was, r.now.Add(-time.Second), ethTracker(t, n, cfg, r.now)
		want, _, _ := fresh.refresh(time.Second)
		// every size is asked ahead a second early, as the next refresh may come later than this one did
		want.FullAt = e.FullAt
		require.Equal(t, want, e, "refresh %d", k)
		if k < settled {
			continue
		}
		assert.Equal(t, 1, trips, "refresh %d", k)
		_, quotes := asked(n, calls, doorQuote)
		if _, plans := asked(n, calls, planSelector); quotes < plans {
			assert.Less(t, quotes, 20, "of %d", plans)
			few++
		} else {
			whole++
			assert.Equal(t, r.now.Unix(), e.FullAt)
			assert.Equal(t, int64(9), e.FullAt-extraOf(t, was).FullAt)
		}
	}
	assert.Equal(t, [2]int{3, 24}, [2]int{whole, few})
}

// The front's plan gives a size that the door wasn't asked for its price, but none next to one that the door refused.
// It stands for the door no more where the door names another amount, or fills one size and refuses another with others
// between.
func TestSpread(t *testing.T) {
	const no = -1
	of := func(xs ...int64) [2][]*big.Int {
		out := make([]*big.Int, len(xs))
		for i, x := range xs {
			if x != no {
				out[i] = big.NewInt(x)
			}
		}
		return [2][]*big.Int{out, {}}
	}
	for _, c := range []struct {
		name          string
		asked, quotes [2][]*big.Int
		planned       [2][]*big.Int
		want          [2][]*big.Int
		stands        bool
	}{
		{"between two that fill", of(1, 4), of(10, 40), of(10, 20, 30, 40), of(10, 20, 30, 40), true},
		{"past one that is refused", of(1, 2), of(10, no), of(10, 20, 30, 40), of(10, no, no, no), true},
		{"below one that is refused", of(3, 4), of(no, 40), of(10, 20, 30, 40), of(no, no, no, 40), true},
		{"all refused with others between", of(1, 4), of(no, no), of(10, 20, 30, 40), of(no, no, no, no), false},
		{"all refused with others past them", of(1, 2), of(no, no), of(10, 20, 30, 40), of(no, no, no, no), false},
		{"every size refused", of(1, 2, 3, 4), of(no, no, no, no), of(10, 20, 30, 40), of(no, no, no, no), true},
		{"between two that are refused", of(1, 2, 4), of(10, no, no), of(10, 20, 30, 40), of(10, no, no, no), false},
		{"none that the plan names between", of(1, 2, 4), of(10, no, no), of(10, 20, 0, 40), of(10, no, no, no), true},
		{"past the last asked", of(1, 2), of(10, 20), of(10, 20, 30, 40), of(10, 20, 30, 40), true},
		{"a size that the plan refuses", of(1, 4), of(10, 40), of(10, 0, 30, 40), of(10, no, 30, 40), true},
		{"a size whose plan reverts", of(1, 4), of(10, 40), of(10, no, 30, 40), of(10, no, 30, 40), true},
		{"filled past a refusal", of(1, 2, 4), of(10, no, 40), of(10, 20, 30, 40), of(10, no, no, 40), false},
		{"refused past one that fills", of(1, 4), of(10, no), of(10, 20, 30, 40), of(10, no, no, no), false},
		{"filled next to a refusal", of(1, 2, 3, 4), of(10, no, 30, 40), of(10, 20, 30, 40), of(10, no, 30, 40), true},
		{"another amount", of(1, 4), of(10, 39), of(10, 20, 30, 40), of(10, 20, 30, 39), false},
		{"no plan where the door fills", of(1, 4), of(10, 40), of(10, 20, 30, 0), of(10, 20, 30, 40), false},
	} {
		for i, plan := range c.planned[0] {
			if plan != nil && plan.Sign() > 0 && i%2 == 0 {
				c.planned[0][i] = new(big.Int).Or(plan, routedTagTest)
			}
		}
		got, stands := spread(of(1, 2, 3, 4), c.asked, c.quotes, c.planned)
		assert.Equal(t, c.want[0], got[0], c.name)
		assert.Equal(t, c.stands, stands, c.name)
	}
}

func TestWithNext(t *testing.T) {
	of := func(xs ...int64) (out []*big.Int) {
		for _, x := range xs {
			out = append(out, big.NewInt(x))
		}
		return out
	}
	points := [2][]*big.Int{of(1, 2, 3, 4, 5, 6), of(1, 2, 3)}
	got := withNext(points, [2][]*big.Int{of(3, 4), of(1, 3)})
	assert.Equal(t, [2][]*big.Int{of(2, 3, 4, 5), of(1, 3)}, got)
	got = withNext(points, [2][]*big.Int{of(1, 5), nil})
	assert.Equal(t, [2][]*big.Int{of(1, 5, 6), nil}, got)
}

// Where the price moved by more than the ends are looked for in, every size is one.
func TestLastEnds(t *testing.T) {
	points := [2][]*big.Int{{big.NewInt(100_000), big.NewInt(150_000), big.NewInt(200_000)}, {big.NewInt(5)}}
	at := func(sizes ...int64) (e Extra) {
		for _, x := range sizes {
			e.Ladders[0] = append(e.Ladders[0], Point{u(x), u(x)})
		}
		return e
	}
	near, far, half := at(100_100, 150_000, 199_900), at(102_000, 150_000, 204_000), at(100_100, 150_000, 204_000)
	assert.Equal(t, [2][]*big.Int{{points[0][0], points[0][2]}, points[1]}, lastEnds(&near, points))
	assert.Equal(t, points, lastEnds(&far, points))
	assert.Equal(t, [2][]*big.Int{points[0][:1], points[1]}, lastEnds(&half, points))
}

// Few sizes stand for all where both ends of every run are among them, though door and plan agree at each one asked.
func TestStands(t *testing.T) {
	sizes := []*big.Int{big.NewInt(1), big.NewInt(2), big.NewInt(3), big.NewInt(4)}
	points := [2][]*big.Int{sizes, nil}
	ends := [2][]*big.Int{{sizes[0], sizes[3]}, nil}
	loan := swapStepPlan{poolPath: 3, stepCount: 1, step1: stepDesc{op: stepOpBorrowOwing}}
	payback := swapStepPlan{poolPath: 3, stepCount: 1, step1: stepDesc{op: stepOpRepayPartial}}
	s := pinned{planStands: true, outputs: [2][]*big.Int{sizes, nil}, routed: [2][]bool{{true, true, true, true}, nil},
		stepPlans: [2][]swapStepPlan{{loan, loan, loan, loan}, nil}, stepOK: [2][]bool{{true, true, true, true}, nil}}
	assert.True(t, s.stands(points, ends))
	s.planStands = false
	assert.False(t, s.stands(points, ends))
	s.planStands = true
	s.stepPlans[0] = []swapStepPlan{payback, payback, loan, loan}
	assert.False(t, s.stands(points, ends))
	assert.True(t, s.stands(points, points))
}

// A pool with two lenders on one pair can pay a few sizes at the other one, and later no more: a gap whose two sides are paid
// alike. Both are asked later too.
func TestBothSidesOfAGapAreAskedLater(t *testing.T) {
	state := func(low string) lentState {
		return lentState{Own: [2]string{"2000000000000000000", "2000000000"},
			Now:   [2][][2]string{{{"4360000000000000000", "5:0:0"}, {"4380000000000000000", "5:1:1"}, {"", "5:0:0"}}, nil},
			Later: &[2][][2]string{{{low, "5:0:0"}, {"4360000000000000000", "none"}, {"", "5:0:0"}}, nil}}
	}
	c := lentCase{States: []lentState{state("4360000000000000000"), state("4200000000000000000")}}
	require.NoError(t, json.Unmarshal([]byte(`[{"pair": 0, "in": 0, "out": 1, "kind": 0, "flags": 5},
		{"pair": 0, "in": 0, "out": 1, "kind": 1, "flags": 5}]`), &c.Lenders))
	for _, quiet := range []bool{false, true} {
		r, set := c.rig(t)
		r.quiet = quiet
		refused := func(e Extra) bool { // in the second state, a moment later
			return slices.ContainsFunc(e.Credit.Ladders[0], func(p Point) bool { return c.States[1].paid(0, p[0].ToBig(), true) == "none" })
		}
		var e Extra
		for k := 0; k < settled || e.FullAt != r.now.Unix(); k++ {
			require.Less(t, k, 4*settled, "it stands")
			e, _, _ = r.refresh(time.Second)
		}
		require.Len(t, e.Credit.gaps(0), 2, "past its own tokens, and where the other lender pays")
		require.True(t, refused(e), "the low side of the second")
		set(1)
		e, _, _ = r.refresh(time.Second)
		assert.NotEmpty(t, e.Credit.gaps(0))
		assert.False(t, refused(e))
	}
}

// Of two lenders of one kind and one pair the second can pay later what the first pays at the refresh, and the pool refuse
// a size under it then. Nothing is quoted there, though each size that was asked fills at both moments, for one charge.
func TestASizeRefusedLaterBetweenTwoLendersOfAKindIsNotQuoted(t *testing.T) {
	c := lentCase{States: []lentState{{Own: [2]string{"2000000000000000000", "2000000000"},
		Now:   [2][][2]string{{{"4600000000000000000", "5:0:0"}, {"", "5:0:1"}}, nil},
		Later: &[2][][2]string{{{"4298000000000000000", "5:0:0"}, {"4302000000000000000", "none"}, {"", "5:0:1"}}, nil}}}}
	require.NoError(t, json.Unmarshal([]byte(`[{"pair": 0, "in": 0, "out": 1, "kind": 0, "flags": 5},
		{"pair": 0, "in": 0, "out": 1, "kind": 0, "flags": 5}]`), &c.Lenders))
	r, _ := c.rig(t)
	refused := u(43e17)
	for k := range settled {
		e, _, _ := r.refresh(time.Second)
		run := e.Credit.Ladders[0]
		require.True(t, run[len(run)-1][0].Gt(refused), "refresh %d", k)
		assert.True(t, slices.ContainsFunc(e.Credit.gaps(0), func(gap [2]Point) bool {
			return gap[0][0].Lt(refused) && gap[1][0].Gt(refused)
		}), "refresh %d: %v", k, run)
	}
}

// The plan doesn't say how much a lender still holds. Where it holds less, an end of a run is refused, and where it
// holds more, the next size past the top fills: the same refresh asks every size. A side that filled none is asked
// every size each time, so it is quoted at the first refresh after its lender lends again.
func TestEverySizeIsAskedWhereAnEndMoved(t *testing.T) {
	for _, quiet := range []bool{false, true} {
		ch := lending(oneLender, oneLoan)
		l := ch.listings[1]
		r := newStandRig(t, ch, ch.node(t, 900))
		r.quiet = quiet
		stand := func() (e Extra) {
			t.Helper()
			for range settled {
				e, _, _ = r.refresh(time.Second)
			}
			require.NotZero(t, e.FullAt, "it stands")
			return e
		}
		top := func(e Extra) uint64 { return e.Credit.Ladders[0][len(e.Credit.Ladders[0])-1][0].Uint64() }
		set := func(reach int64, custody int64) {
			r.n.mu.Lock()
			defer r.n.mu.Unlock()
			l.route[0].routeTo, l.route[0].custodyTo = reach, custody
		}
		require.Greater(t, top(stand()), uint64(49e17))

		set(31e17, 2e18)
		e, _, _ := r.refresh(time.Second)
		require.NotEmpty(t, e.Credit.Ladders[0])
		assert.LessOrEqual(t, top(e), uint64(31e17), "no size that its lender refuses now")
		assert.Greater(t, top(e), uint64(2e18), "and the routed ones that it doesn't")

		low := top(stand())
		set(5e18, 2e18)
		e, _, _ = r.refresh(time.Second)
		assert.Greater(t, top(e), low, "a larger size as soon as it lends for one")

		// the side fills nothing: the pool holds none of the token and its lender lends none
		ch.balances[[2]common.Address{testUSDC, testPoolA}] = new(big.Int)
		set(1, 0)
		e = stand()
		require.Empty(t, e.Credit.Ladders[0])
		set(0, 0)
		e, _, _ = r.refresh(time.Second)
		assert.NotEmpty(t, e.Credit.Ladders[0], "quoted at the first refresh after its lender lends")
	}
}

// Every answer of the head read is compared: a listing whose maker, pool or lender moved is asked the plan of every size.
func TestAnotherHeadAnswerAsksEverySizesPlan(t *testing.T) {
	for name, move := range map[string]func(*fakeChain){
		"a new word":            func(ch *fakeChain) { ch.listings[1].view.Word.SetBit(ch.listings[1].view.Word, 200, 1) },
		"another balance":       func(ch *fakeChain) { ch.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(7_100e6) },
		"another lender":        func(ch *fakeChain) { ch.lenders[testPoolA] = append(ch.lenders[testPoolA], fakeLender{1, 0, 0}) },
		"another setting":       func(ch *fakeChain) { ch.listings[1].settings = shl(5|7<<18, 160) },
		"another session word":  func(ch *fakeChain) { ch.listings[1].session = big.NewInt(9) },
		"another way of paying": func(ch *fakeChain) { ch.listings[1].view.CreditMode = 1 },
	} {
		ch := lending(oneLender, oneLoan)
		if ch.listings[1].view.Word == nil {
			ch.listings[1].view.Word = new(big.Int)
		}
		r := newStandRig(t, ch, ch.node(t, 900))
		r.quiet = true
		for range settled {
			r.refresh(time.Second)
		}
		_, calls, _ := r.refresh(time.Second)
		still, _ := asked(r.n, calls, planSelector)
		r.n.mu.Lock()
		move(ch)
		r.n.mu.Unlock()
		_, calls, _ = r.refresh(time.Second)
		head, _ := asked(r.n, calls, planSelector)
		assert.Greater(t, head, 2*still, name)
	}
}

// A listing on a front read at the head is read in two requests from its second refresh on: the head, then its sizes with
// every moment of its window beside them. One that reads a price print takes four, and its sources' entries are read from
// storage until two reads half an hour apart agree.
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

func u(x int64) *uint256.Int { return uint256.NewInt(uint64(x)) }

// The ends of a ladder's runs are its first and last point and both sides of every change of the charge or marked step.
func TestEndsOfALaddersRuns(t *testing.T) {
	var run []Point
	for k := range int64(8) {
		run = append(run, Point{u(100 * (k + 1)), u(k + 1)})
	}
	e := Extra{Credit: &Credit{Ladders: [2][]Point{run, nil}, From: [2]int{3, 0},
		StepGas: &[2][]int64{{1, 1, 1, 5, 5, 6, 6, 6}, nil}}}
	assert.Equal(t, "[100 300 400 500 600 800]", fmt.Sprint(e.ends()[0]))
	assert.Empty(t, e.ends()[1])
	few := Extra{Credit: &Credit{Ladders: [2][]Point{{run[0], run[2], run[3], run[4], run[5], run[7]}, nil}, From: [2]int{2, 0},
		StepGas: &[2][]int64{{1, 1, 5, 5, 6, 6}, nil}}}
	assert.True(t, few.agrees(&e))
	few.Credit.StepGas[0][3] = 6
	assert.False(t, few.agrees(&e), "another charge")
	few.Credit.StepGas[0][3] = 5
	few.Credit.Ladders[0][5][1] = u(7)
	assert.False(t, few.agrees(&e), "another output")
	few.Credit.Ladders[0][5][1] = u(8)
	few.Credit.Ladders[1] = run[:1]
	assert.False(t, few.agrees(&e), "a side that fills again")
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

// Where time alone can move a price, where a hook or an asset module has a word in a fill, where a lender has a least loan
// or can't be read or isn't known, and where no lender stands behind a size, all sizes are asked.
func TestWhereAllSizesAreAsked(t *testing.T) {
	v, plan := zeroView(), &planRead{}
	v.Scopes = 1 << 1 // it reads no print
	steps := func(change func(*stepRead)) *stepRead {
		sr := &stepRead{kinds: [2][]uint8{{lenderMorphoBlue}, {lenderVenus}}}
		if change != nil {
			change(sr)
		}
		return sr
	}
	stock := zeroView()
	stock.PairWord = new(big.Int).SetBit(new(big.Int), pairAssetBit, 1)
	assert.True(t, ruleOf(v, 0, nil, plan, steps(nil)).few)
	assert.False(t, ruleOf(v, 0, nil, plan, steps(nil)).two)
	assert.False(t, ruleOf(v, 0, nil, plan, steps(nil)).every)
	assert.True(t, ruleOf(v, 0, nil, plan, steps(func(sr *stepRead) { sr.kinds[0] = []uint8{31, 15, lenderAaveV4} })).few)
	lent := ruleOf(v, 0, nil, plan, steps(func(sr *stepRead) { sr.twoLend[1] = true }))
	assert.True(t, lent.two && lent.few && !lent.every)
	assert.False(t, steps(nil).holes(0))
	for _, kind := range []uint8{lenderMoolah, 40} {
		assert.True(t, steps(func(sr *stepRead) { sr.kinds[0] = append(sr.kinds[0], kind) }).holes(0))
	}
	print := v
	print.Scopes = 0
	assert.True(t, ruleOf(print, 0, nil, plan, steps(nil)).every)
	for name, r := range map[string]askRule{
		"a safety hook":               ruleOf(v, 1, nil, plan, steps(nil)),
		"a guarded source":            ruleOf(v, 0, []common.Address{testHook}, plan, steps(nil)),
		"a tokenized stock":           ruleOf(stock, 0, nil, plan, steps(nil)),
		"no lender":                   ruleOf(v, 0, nil, nil, nil),
		"a pool that names no steps":  ruleOf(v, 0, nil, plan, nil),
		"a lender that can't be read": ruleOf(v, 0, nil, plan, steps(func(sr *stepRead) { sr.incomplete[0] = true })),
		"a lender of a kind not known": ruleOf(v, 0, nil, plan, steps(func(sr *stepRead) {
			sr.kinds[0] = append(sr.kinds[0], 40)
		})),
		"a least loan": ruleOf(v, 0, nil, plan, steps(func(sr *stepRead) {
			sr.kinds[1] = append(sr.kinds[1], lenderMoolah)
		})),
	} {
		assert.False(t, r.few, name)
	}
}
