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

// The state a refresh writes from the few sizes that answer for the others is the one it writes from every size at every
// moment: after a full read, and in the first refresh a second after the pool moved. A pool with a safety hook is read the
// second way, and the hook changes nothing else but the gas limit. A state that stands was drawn once less than the one
// read beside it, so its gaps can be the wider ones: from then on each has to hold every size of the other (holds).
func TestFewSizesGiveTheStateOfAllSizes(t *testing.T) {
	test.SkipCI(t) // minutes under -race
	for _, c := range readLentCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			var few, all *standRig
			var setFew, setAll func(int)
			inOneSecond(func() {
				few, setFew = c.rig(t)
				all, setAll = c.rig(t)
			})
			all.ch.poolAnswer(testPoolA, "safetyHooks", packOut(fakePoolABI, "safetyHooks", []common.Address{testHook}))
			alike := true
			for k := range c.States {
				setFew(k)
				setAll(k)
				for i := range settled {
					later := stillFor + time.Second // past stillFor, so that every refresh reads the block's sizes anew
					if k > 0 && i == 0 {
						later = time.Second
					}
					got, less, _ := few.refresh(later)
					want, more, _ := all.refresh(later)
					msg := fmt.Sprintf("state %d, refresh %d", k, i)
					alike = alike && (got.Head == "" || got.FullAt == few.now.Unix())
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
						assert.Equal(t, was, at, "every size once at the block")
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

// The same where time alone moves what the front pays: less later, or an end of the pool's own tokens that another block
// has elsewhere.
func TestFewSizesGiveTheStateOfAllSizesWhereTheFrontMoves(t *testing.T) {
	test.SkipCI(t)
	for name, move := range map[string]func(*fakeListing){
		"less is paid later":              func(l *fakeListing) { l.decayPpmPerS = 40 },
		"the end of its own tokens moves": func(l *fakeListing) { l.route[0].laterAt, l.route[0].laterTo = 901, 22e17 },
	} {
		var a, b *standRig
		inOneSecond(func() {
			few, all := lending(oneLender, oneLoan), lending(oneLender, oneLoan)
			move(few.listings[1])
			move(all.listings[1])
			all.poolAnswer(testPoolA, "safetyHooks", packOut(fakePoolABI, "safetyHooks", []common.Address{testHook}))
			a, b = newStandRig(t, few, few.node(t, 900)), newStandRig(t, all, all.node(t, 900))
		})
		for k := range settled {
			got, _, _ := a.refresh(stillFor + time.Second)
			want, _, _ := b.refresh(stillFor + time.Second)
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

// A pool with two lenders on one pair can pay a few sizes at the other one, and later no more: a gap whose two sides are paid
// alike. The refreshes that ask the ends of the runs alone ask both sides later too, though they look like the inside of one.
func TestAListingThatStandsIsAskedOnBothSidesOfAGapLater(t *testing.T) {
	state := func(low string) lentState {
		return lentState{Own: [2]string{"2000000000000000000", "2000000000"},
			Now:   [2][][2]string{{{"4360000000000000000", "5:0:0"}, {"4380000000000000000", "5:1:1"}, {"", "5:0:0"}}, nil},
			Later: &[2][][2]string{{{low, "5:0:0"}, {"4360000000000000000", "none"}, {"", "5:0:0"}}, nil}}
	}
	c := lentCase{States: []lentState{state("4360000000000000000"), state("4200000000000000000")}}
	require.NoError(t, json.Unmarshal([]byte(`[{"pair": 0, "in": 0, "out": 1, "kind": 0, "flags": 5},
		{"pair": 0, "in": 0, "out": 1, "kind": 1, "flags": 5}]`), &c.Lenders))
	r, set := c.rig(t)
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
	e, _, _ = r.refresh(time.Second) // at the ends alone, and so whole
	assert.NotEmpty(t, e.Credit.gaps(0))
	assert.False(t, refused(e))
}

// What the head answers doesn't say how much a lender still holds. Where it holds less, an end of a run is refused, and the
// same refresh reads every size; a side that filled none is asked every size each time, so it is quoted at the first refresh
// after its lender lends again.
func TestAListingThatStandsIsReadWholeWhereAnEndMoved(t *testing.T) {
	ch := lending(oneLender, oneLoan)
	l := ch.listings[1]
	r := newStandRig(t, ch, ch.node(t, 900))
	stand := func() (e Extra) {
		t.Helper()
		for range settled {
			e, _, _ = r.refresh(time.Second)
		}
		require.NotEmpty(t, e.Head, "it stands")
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

	// the side fills nothing: the pool holds none of the token and its lender lends none
	ch.balances[[2]common.Address{testUSDC, testPoolA}] = new(big.Int)
	set(1, 0)
	e = stand()
	require.Empty(t, e.Credit.Ladders[0])
	set(0, 0)
	e, _, _ = r.refresh(time.Second)
	assert.NotEmpty(t, e.Credit.Ladders[0], "quoted at the first refresh after its lender lends")
}

// Every answer of the head read is compared: a listing whose maker, pool or lender moved is read at every size.
func TestAnotherHeadAnswerReadsEverySize(t *testing.T) {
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
		for range settled {
			r.refresh(time.Second)
		}
		_, calls, _ := r.refresh(time.Second)
		still, _ := asked(r.n, calls, doorQuote)
		r.n.mu.Lock()
		move(ch)
		r.n.mu.Unlock()
		_, calls, _ = r.refresh(time.Second)
		head, _ := asked(r.n, calls, doorQuote)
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
// or can't be read, and where no lender stands behind a size, all sizes are asked.
func TestWhereAllSizesAreAsked(t *testing.T) {
	v, plan := zeroView(), &planRead{}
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
	assert.True(t, ruleOf(v, 0, nil, plan, steps(func(sr *stepRead) { sr.twoLend[1] = true })).two)
	for name, r := range map[string]askRule{
		"a safety hook":               ruleOf(v, 1, nil, plan, steps(nil)),
		"a guarded source":            ruleOf(v, 0, []common.Address{testHook}, plan, steps(nil)),
		"a tokenized stock":           ruleOf(stock, 0, nil, plan, steps(nil)),
		"no lender":                   ruleOf(v, 0, nil, nil, nil),
		"a pool that names no steps":  ruleOf(v, 0, nil, plan, nil),
		"a lender that can't be read": ruleOf(v, 0, nil, plan, steps(func(sr *stepRead) { sr.incomplete[0] = true })),
		"a least loan": ruleOf(v, 0, nil, plan, steps(func(sr *stepRead) {
			sr.kinds[1] = append(sr.kinds[1], lenderMoolah)
		})),
	} {
		assert.False(t, r.few, name)
	}
}
