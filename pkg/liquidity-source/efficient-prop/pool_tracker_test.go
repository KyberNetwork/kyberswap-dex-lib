package efficientprop

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// trackedChain is listing 1 of a WETH/USDC front at about 3,000 USDC, levels widening with size: selling up to
// 5 WETH, buying up to 10,000 USDC, with a minimum fill on each side.
func trackedChain() *fakeChain {
	chain := testChain()
	l := chain.listings[1]
	l.sides = [2]fakeSide{
		{rungs: []fakeRung{{1e18, 3, 1e9}, {2e18, 2997, 1e12}, {5e18, 2990, 1e12}}, minOut: 1e6},
		{rungs: []fakeRung{{3000e6, 333_000_333, 1}, {10_000e6, 332_000_000, 1}}, minOut: 1e14},
	}
	chain.balances[[2]common.Address{testWETH, testPoolA}] = big.NewInt(9e18)
	chain.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(40_000e6)
	return chain
}

// listed is the chain's listing 1 as the lister records it, with the decimals the pool service adds after listing.
func listed(t *testing.T, n *node) entity.Pool {
	t.Helper()
	u, err := NewPoolsListUpdater(testConfig(), n.client())
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.NotEmpty(t, pools)
	p := pools[0]
	p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6
	return p
}

func track(t *testing.T, n *node, p entity.Pool) entity.Pool {
	t.Helper()
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	return got
}

func extraOf(t *testing.T, p entity.Pool) Extra {
	t.Helper()
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
	return e
}

// Both directions are sampled by the door's own quote at one block and at no gas price (tip 0), every point is
// exactly the door's answer, and the reserves are the listing's pool's custody.
func TestTrackerSamplesTheDoorAtOneBlockAndTipZero(t *testing.T) {
	chain := trackedChain()
	n := chain.node(t, 1234)
	p := listed(t, n)
	before := len(n.calls())

	got := track(t, n, p)
	assert.Equal(t, uint64(1234), got.BlockNumber)
	assert.Equal(t, entity.PoolReserves{"9000000000000000000", "40000000000"}, got.Reserves)

	e := extraOf(t, got)
	assert.Equal(t, uint64(1e8), e.TipCapWei)
	// valid until the sampled window's end, the state's age bound plus the allowance, short of the word's end
	v := chain.listings[1].view
	assert.Equal(t, uint64(got.Timestamp)+uint64(maxAge/time.Second)+subSecondInclusionAllowance, e.ValidUntil)
	assert.Less(t, e.ValidUntil, validUntil(v, 30_000, 0))
	assert.Equal(t, uint64(subSecondInclusionAllowance), e.Allowance, "Base's default allowance")
	for dir := range 2 {
		require.NotEmpty(t, e.Ladders[dir], "direction %d", dir)
		for _, pt := range e.Ladders[dir] {
			want, err := chain.listings[1].sides[dir].quote(pt[0].ToBig())
			require.NoError(t, err)
			assert.Equal(t, want, pt[1].ToBig())
		}
	}
	// the ladder ends at the last size the door fills: 5 WETH, 10,000 USDC at most
	top0 := e.Ladders[0][len(e.Ladders[0])-1][0]
	assert.LessOrEqual(t, top0.Uint64(), uint64(5e18))

	calls := n.calls()[before:]
	require.NotEmpty(t, calls)
	assert.Equal(t, "latest", calls[0].tag, "the first read takes the block")
	quotes := 0
	for _, c := range calls {
		assert.False(t, c.gasPrice, "a quote at a gas price is at a tip")
		if c.tag != "latest" {
			assert.Equal(t, hexutil.EncodeUint64(1234), c.tag)
		}
		if len(c.data) >= 4 && hexutil.Encode(c.data[:4]) == "0xb6466384" {
			quotes++
			assert.Equal(t, hexutil.EncodeUint64(1234), c.tag, "every quote is pinned")
		}
	}
	assert.Greater(t, quotes, 20)
}

// The simulator of a tracked listing never pays more than the door at the same state, at any size, either way.
func TestSimulatorOfATrackedListingNeverQuotesAboveTheDoor(t *testing.T) {
	chain := trackedChain()
	n := chain.node(t, 1234)
	p := track(t, n, listed(t, n))
	// a second refresh sizes from the first ladder
	p = track(t, n, p)

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	tokens := [2]string{hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])}
	tops := [2]int64{6e18, 12_000e6}
	rng := rand.New(rand.NewSource(3))
	quoted := 0
	for dir := range 2 {
		for range 2000 {
			x := big.NewInt(rng.Int63n(tops[dir]) + 1)
			res, err := calc(sim, tokens[dir], tokens[1-dir], x, nil)
			if err != nil {
				continue
			}
			want, err := chain.listings[1].sides[dir].quote(x)
			require.NoError(t, err, "direction %d: the simulator quotes %s where the door refuses", dir, x)
			require.LessOrEqual(t, res.TokenAmountOut.Amount.Cmp(want), 0, "direction %d at %s", dir, x)
			// and it gives up little: the chord of a concave walk sampled densely
			diff := new(big.Int).Sub(want, res.TokenAmountOut.Amount)
			assert.LessOrEqual(t, new(big.Int).Mul(diff, big.NewInt(10_000)).Cmp(new(big.Int).Mul(want, big.NewInt(50))), 0,
				"direction %d at %s: more than 50 bp under the door", dir, x)
			quoted++
		}
	}
	assert.Greater(t, quoted, 2000)
}

// The state is stamped with the refresh block's own time, read in the pinned probe, so its age runs from the state
// it holds, not from the end of the refresh's reads.
func TestTrackerStampsTheBlocksTime(t *testing.T) {
	chain := trackedChain()
	n := chain.node(t, 1234)
	n.time = uint64(time.Now().Unix()) - 4
	p := track(t, n, listed(t, n))
	assert.Equal(t, int64(n.time), p.Timestamp)

	// a listing not quoted is stamped the same way
	chain.listings[1].view.CreditMode = 1
	p = track(t, n, p)
	assert.Equal(t, int64(n.time), p.Timestamp)
}

// A later refresh probes past the last ladder's top, so a listing whose depth grew is followed.
func TestTrackerProbesPastTheLastTop(t *testing.T) {
	chain := trackedChain()
	n := chain.node(t, 1234)
	p := track(t, n, listed(t, n))
	top := extraOf(t, p).Ladders[0]
	topIn := top[len(top)-1][0].ToBig()

	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	sizes := tr.probeSizes(p, 0, big.NewInt(40_000e6))
	assert.Contains(t, sizes, new(big.Int).Lsh(topIn, 1))
	assert.Contains(t, sizes, new(big.Int).Lsh(topIn, 2))
	for k := 1; k < len(sizes); k++ {
		assert.Equal(t, 1, sizes[k].Cmp(sizes[k-1]), "ascending, no repeats")
	}
}

// A dark side has no ladder, and the token it would pay out is no liquidity.
func TestTrackerDarkSide(t *testing.T) {
	chain := trackedChain()
	chain.listings[1].sides[1].dark = true
	n := chain.node(t, 1234)
	p := track(t, n, listed(t, n))
	e := extraOf(t, p)
	assert.NotEmpty(t, e.Ladders[0])
	assert.Empty(t, e.Ladders[1])
	assert.Equal(t, entity.PoolReserves{"0", "40000000000"}, p.Reserves)
}

// A listing with no credit mode has no route, so its reserve stays what its pool holds where its ladder's top is more:
// a size past it is refused, as on a token whose balance fell under what the pool counts.
func TestTrackerReserveOfAPlainListingIsItsPoolsBalance(t *testing.T) {
	chain := trackedChain()
	chain.balances[[2]common.Address{testUSDC, testPoolA}] = big.NewInt(1_000e6)
	n := chain.node(t, 1234)
	p := track(t, n, listed(t, n))
	run := extraOf(t, p).Ladders[0]
	require.Greater(t, run[len(run)-1][1].Uint64(), uint64(1_000e6))
	assert.Equal(t, "1000000000", p.Reserves[1])
}

// A listing of credit mode 3 is not quoted, and not sampled: a WORD listing, and a PRINT listing.
func TestTrackerSkipsAListingThatAlwaysRoutes(t *testing.T) {
	for _, kind := range []string{"WORD", "PRINT"} {
		chain := trackedChain()
		n := chain.node(t, 1234)
		if kind == "PRINT" {
			chain, n = printListing(t, 0, 8_000)
		}
		p := listed(t, n)
		require.NotEmpty(t, extraOf(t, track(t, n, p)).Ladders[0], "%s: served with no credit mode", kind)
		chain.listings[1].view.CreditMode = creditModeAlways
		before := len(n.calls())
		p = track(t, n, p)
		e := extraOf(t, p)
		assert.Empty(t, e.Ladders[0], kind)
		assert.Empty(t, e.Ladders[1], kind)
		assert.Equal(t, uint8(creditModeAlways), e.CreditMode, kind)
		assert.Equal(t, entity.PoolReserves{"0", "0"}, p.Reserves, kind)
		for _, c := range n.calls()[before:] {
			assert.NotEqual(t, "0xb6466384", hexutil.Encode(c.data[:min(4, len(c.data))]), kind)
		}
		_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
	}
}

// A listing whose tip cap fell under the configured floor after it was listed is not quoted, and keeps its cap in
// the state.
func TestTrackerSkipsAListingUnderTheTipCapFloor(t *testing.T) {
	chain := trackedChain()
	n := chain.node(t, 1234)
	p := listed(t, n)
	chain.listings[1].view.TipCap = 0x7005 // 5e7 wei
	cfg := testConfig()
	cfg.MinTipCapWei = 1e8
	tr, err := NewPoolTracker(cfg, n.client())
	require.NoError(t, err)
	p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	e := extraOf(t, p)
	assert.Empty(t, e.Ladders[0])
	assert.Empty(t, e.Ladders[1])
	assert.Equal(t, uint64(5e7), e.TipCapWei)
	assert.Equal(t, entity.PoolReserves{"0", "0"}, p.Reserves)
	_, logged := capsLogged.Load(doorKey(cfg.ChainID, cfg.Fronts[0].Address, 1))
	assert.True(t, logged, "the log says why")
}

// The configured inclusion allowance goes into the state, for route finding.
func TestTrackerCarriesTheInclusionAllowance(t *testing.T) {
	chain := trackedChain()
	n := chain.node(t, 1234)
	cfg := testConfig()
	cfg.InclusionAllowance = 7
	tr, err := NewPoolTracker(cfg, n.client())
	require.NoError(t, err)
	p, err := tr.GetNewPoolState(context.Background(), listed(t, n), pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.Equal(t, uint64(7), extraOf(t, p).Allowance)
}

// fill is a block a fill may land in: its second, its number and the sub-second BaseTime stores in it (-1: the
// head's, where the front's clock does not read BaseTime).
type fill struct {
	at, number uint64
	sub        int64
}

// fills are the blocks a fill quoted from the state may land in: on the fake chain's mode 2 clock every block from the
// state's on, 200 ms apart, by the count where the count places the state's block in its own second; where it does not,
// the front reads BaseTime, so by BaseTime's reading at the state's block, each block storing its own sub-second, and
// in each second also its last moment (999 ms), the latest any block of that second may store. On its mode 0 clock
// every second. None after until.
func (c *fakeChain) fills(p entity.Pool, until uint64) []fill {
	var out []fill
	if c.clockMode == 0 {
		for at := uint64(p.Timestamp); at <= until; at++ {
			out = append(out, fill{at, p.BlockNumber, -1})
		}
		return out
	}
	if count := c.clockMs0 + (p.BlockNumber-c.clockBlock0)*200; count/1000 == uint64(p.Timestamp) {
		for number := p.BlockNumber; ; number++ {
			at := (c.clockMs0 + (number-c.clockBlock0)*200) / 1000
			if at > until {
				return out
			}
			out = append(out, fill{at, number, -1})
		}
	}
	ms0 := uint64(p.Timestamp)*1000 + c.subMs
	for k := uint64(0); ; k++ {
		ms := ms0 + k*200
		if ms/1000 > until {
			return out
		}
		number := p.BlockNumber + k
		out = append(out, fill{ms / 1000, number, int64(ms % 1000)})
		if next := ms + 200; next/1000 != ms/1000 && ms%1000 != 999 {
			out = append(out, fill{ms / 1000, number, 999})
		}
	}
}

// checkWindow prices the state's simulator against the door in every block a fill quoted from it may land in, at
// sizes on and between the ladder's points: it never pays more.
func checkWindow(t *testing.T, chain *fakeChain, p entity.Pool) {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	e := extraOf(t, p)
	require.LessOrEqual(t, e.ValidUntil, uint64(p.Timestamp)+uint64(maxAge/time.Second)+e.Allowance,
		"valid past the sampled window")
	l := chain.listings[1]
	tokens := [2]string{hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])}
	checked := 0
	for dir := range 2 {
		for _, x := range forkSizes(e.Ladders[dir]) {
			res, err := calc(sim, tokens[dir], tokens[1-dir], x, nil)
			if err != nil {
				continue
			}
			for _, b := range chain.fills(p, e.ValidUntil) {
				door, err := chain.quoteAtSub(l, dir, x, b.at, b.number, b.sub)
				require.NoError(t, err, "direction %d at %s: the door refuses in block %+v", dir, x, b)
				nowMs, _ := chain.clockAtSub(b.at, b.number, b.sub)
				require.LessOrEqual(t, res.TokenAmountOut.Amount.Cmp(door), 0,
					"direction %d at %s: the state pays %s, the door at +%d ms %s", dir, x, res.TokenAmountOut.Amount,
					nowMs-uint64(p.Timestamp)*1000, door)
				checked++
			}
		}
	}
	assert.Greater(t, checked, 100)
}

// A size the door fills at the block's time but refuses later in the window (a listing whose depth or source runs
// out within it) is no point: the ladder ends below it.
func TestTrackerDropsASizeRefusedLaterInTheWindow(t *testing.T) {
	chain := trackedChain()
	l := chain.listings[1]
	l.shrinkAt, l.shrinkTo = uint64(time.Now().Unix())+5, 2e18
	n := chain.node(t, 1234)
	p := track(t, n, listed(t, n))
	ladder0 := extraOf(t, p).Ladders[0]
	require.NotEmpty(t, ladder0)
	assert.LessOrEqual(t, ladder0[len(ladder0)-1][0].Uint64(), uint64(2e18))
	assert.NotEmpty(t, extraOf(t, p).Ladders[1], "the other side is not shrunk")
}

// Where the window's end is not sampled, on a node that takes a block override and ignores it, nothing says the door
// still fills the ladder there: a listing that reads no price is quoted no later than its block's own second, as one
// whose print's life is not read is.
func TestTrackerQuotesAnUnsampledWindowNoLaterThanItsBlock(t *testing.T) {
	chain := trackedChain()
	l := chain.listings[1]
	n := chain.node(t, 1234)
	l.shrinkAt, l.shrinkTo = n.time+5, 2e18
	n.ignoreOverrides = true
	p := track(t, n, listed(t, n))
	require.NotEmpty(t, extraOf(t, p).Ladders[0])
	assert.Equal(t, uint64(p.Timestamp), extraOf(t, p).ValidUntil)
}

// A refresh one of whose reads the node refuses fails, whichever read it is, so the state held stands: behind one url a
// node may lack the block another has just answered. No refusal is taken for the listing's answer.
func TestTrackerFailsARefreshTheNodeRefusesAReadOf(t *testing.T) {
	plain := func(t *testing.T) *node { return trackedChain().node(t, 1234) }
	printing := func(t *testing.T) *node { _, n := printListing(t, 0, 30_000); return n }
	guarded := func(t *testing.T) *node { _, n := guardedListing(t, 400); return n }
	for _, c := range []struct {
		name   string
		node   func(*testing.T) *node
		refuse func(*node)
	}{
		{"the window's sample", plain, func(n *node) { n.refuseOverridesAfter = n.time }},
		{"the print's life", printing, func(n *node) { n.refuseOverridesAfter = n.time + 3 }},
		{"a source's entry", printing, func(n *node) { n.refuseSlot = sourceEntrySlot(1) }},
		// 200 ms after the state's block, in its second: no print-life probe asks it
		{"a hold's first block", guarded, func(n *node) { n.refuseNumber = n.block + 1 }},
		{"every override", printing, func(n *node) { n.refuseOverrides = true }},
	} {
		n := c.node(t)
		p := track(t, n, listed(t, n))
		require.NotEmpty(t, extraOf(t, p).Ladders[0], c.name)
		c.refuse(n)
		tr, err := NewPoolTracker(testConfig(), n.client())
		require.NoError(t, err)
		_, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		assert.Error(t, err, c.name)
	}
}

// ValidUntil is the sampled window's end: a simulator built from the state and kept past the state's age bound quotes
// no fill landing after the last sample, where an aging listing pays less.
func TestTrackerValidUntilIsTheSampledWindowsEnd(t *testing.T) {
	chain := trackedChain()
	chain.listings[1].decayPpmPerS = 100
	n := chain.node(t, 1234)
	p := track(t, n, track(t, n, listed(t, n)))
	e := extraOf(t, p)
	end := uint64(p.Timestamp) + uint64(maxAge/time.Second) + e.Allowance
	assert.Equal(t, end, e.ValidUntil)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	assert.True(t, sim.validAtMs((end-e.Allowance)*1000), "a fill landing at the window's end")
	assert.False(t, sim.validAtMs((end-e.Allowance+1)*1000), "a fill landing after the window's end")
}

// printListing is listing 1 of the tracked chain reading a price print (scopes, its fence kind PRINT 0 or SESSION 6),
// its levels aging, the print made 2 s before the head with a max age of maxAgeMs.
func printListing(t *testing.T, scopes uint8, maxAgeMs uint64) (*fakeChain, *node) {
	chain := trackedChain()
	chain.subMs = 400
	l := chain.listings[1]
	l.view.Scopes = scopes
	l.decayPpmPerS = 100
	n := chain.node(t, 1234)
	l.printMs, l.printMaxAgeMs = n.time*1000+400-2_000, maxAgeMs
	return chain, n
}

// printEndSecond is the last second whose last block finds alive a print whose age clock may reach endMs.
func printEndSecond(chain *fakeChain, endMs uint64) uint64 {
	lastBlock := func(at uint64) uint64 { return chain.clockMs0 + (at*1000+999-chain.clockMs0)/200*200 }
	want := endMs/1000 + 1
	for lastBlock(want) > endMs {
		want--
	}
	return want
}

// A SESSION listing reads a price print as a PRINT listing does: it is quoted only as far as the print lives.
func TestTrackerQuotesASessionListingAsFarAsItsPrintLives(t *testing.T) {
	chain, n := printListing(t, 6, 8_000)
	require.Equal(t, uint8(3), (chain.listings[1].view.Scopes>>1)&3, "the fence kind SESSION")
	p := track(t, n, track(t, n, listed(t, n)))
	e := extraOf(t, p)
	require.NotEmpty(t, e.Ladders[0])
	l := chain.listings[1]
	assert.Equal(t, printEndSecond(chain, l.printMs+l.printMaxAgeMs), e.ValidUntil)
	checkWindow(t, chain, p)
}

// sessionWord is a session word (record word 13): its closedAfter (bits 0-15, s) and offBase (bits 16-31, 0.1 bp).
func sessionWord(closedAfterS, offBase uint64) *big.Int {
	return new(big.Int).SetUint64(closedAfterS | offBase<<16)
}

// closingListing is printListing's listing bound SESSION with a closed phase: its max age in its settings word too, as
// the front stores it, and its print ageMs old at the state's block. No level ages, as none of the front's does, and in
// the closed phase the band around the stale print cuts every output by 5,000 ppm at first and 40 ppm less a second.
func closingListing(t *testing.T, closedAfterS, maxAgeMs, ageMs uint64) (*fakeChain, *node) {
	chain, n := printListing(t, 6, maxAgeMs)
	l := chain.listings[1]
	l.settings = new(big.Int).SetUint64(maxAgeMs << 48)
	l.session = sessionWord(closedAfterS, 2_000)
	l.printMs = n.time*1000 + chain.subMs - ageMs
	l.decayPpmPerS, l.bandCutPpm, l.bandEasePpmPerS = 0, 5_000, 40
	return chain, n
}

// unquoted checks that p's state holds no quote.
func unquoted(t *testing.T, p entity.Pool, name string) {
	t.Helper()
	e := extraOf(t, p)
	assert.Empty(t, e.Ladders[0], name)
	assert.Empty(t, e.Ladders[1], name)
	assert.Zero(t, e.ValidUntil, name)
	assert.Equal(t, entity.PoolReserves{"0", "0"}, p.Reserves, name)
}

// A SESSION listing with a closed phase (its session word's closedAfter nonzero) is quoted in either phase, and never
// over a change of phase: with its print fresh (the open phase) as far as the print lives, and with it at least
// closedAfter old (the closed phase) for the whole window, at what the door fills at the window's start, since the band
// around the stale print only eases. Between the two the door refuses, and nothing is quoted. The session word is read
// from the front's storage at the state's block.
func TestTrackerQuotesASessionListingInEitherPhase(t *testing.T) {
	const maxAgeMs = 60_000
	// the low 8 bits of the second delay, and the low 14 of the third, read 30 s: a shorter read of closedAfter takes
	// them for a delay under the max age and leaves the listing out
	for _, closedAfter := range []uint64{62, 256 + 30, 16_384 + 30, 21_600} {
		name := fmt.Sprintf("closedAfter %d, ", closedAfter)

		chain, n := closingListing(t, closedAfter, maxAgeMs, maxAgeMs-5_000)
		p := track(t, n, track(t, n, listed(t, n)))
		e := extraOf(t, p)
		require.NotEmpty(t, e.Ladders[0], name+"open phase")
		require.NotEmpty(t, e.Ladders[1], name+"open phase")
		assert.Equal(t, printEndSecond(chain, chain.listings[1].printMs+maxAgeMs), e.ValidUntil, name+"open phase")
		checkWindow(t, chain, p)
		assert.NotEmpty(t, sloadReads(chain, n, recordSlot(1, 13)), "%s: the session word is in the head read", name)

		_, n = closingListing(t, closedAfter, maxAgeMs, closedAfter*1000-1_000)
		unquoted(t, track(t, n, track(t, n, listed(t, n))), name+"a second before the closed phase")

		for _, past := range []uint64{0, 10_000} {
			chain, n = closingListing(t, closedAfter, maxAgeMs, closedAfter*1000+past)
			p = track(t, n, track(t, n, listed(t, n)))
			e = extraOf(t, p)
			require.NotEmpty(t, e.Ladders[0], name+"closed phase")
			require.NotEmpty(t, e.Ladders[1], name+"closed phase")
			assert.Equal(t, uint64(p.Timestamp)+uint64(maxAge/time.Second)+e.Allowance, e.ValidUntil,
				name+"closed phase")
			for dir, l := range e.Ladders {
				for _, pt := range l {
					door, err := chain.quoteAtSub(chain.listings[1], dir, pt[0].ToBig(), n.time, n.block, -1)
					require.NoError(t, err)
					require.Equal(t, door, pt[1].ToBig(), name+"the door's answer at the block, the window's least")
				}
			}
			checkWindow(t, chain, p)
		}
	}
}

// Between a SESSION listing's two phases the door refuses, for at least as long as closedAfter is past the listing's max
// age. Where that may be under two seconds the seconds asked could step over it and quote a fill that lands in it, or at
// the closed phase's first moment, below every sample: the listing is not quoted in either phase. Of two seconds it is.
func TestTrackerLeavesOutASessionListingWhosePhasesMayMeet(t *testing.T) {
	const closedAfter = 60
	for _, c := range []struct {
		name     string
		maxAgeMs uint64
		quoted   bool
	}{
		{"two seconds apart", 58_000, true},
		{"a millisecond less", 58_001, false},
		{"at once", 60_000, false},
		{"the closed phase's delay inside the max age", 65_535, false},
	} {
		for _, ageMs := range []uint64{2_000, 57_000, 70_000} {
			name := fmt.Sprintf("%s, a print of %d ms", c.name, ageMs)
			_, n := closingListing(t, closedAfter, c.maxAgeMs, ageMs)
			p := track(t, n, track(t, n, listed(t, n)))
			if !c.quoted {
				unquoted(t, p, name)
				continue
			}
			e := extraOf(t, p)
			assert.NotEmpty(t, e.Ladders[0], name)
			assert.NotEmpty(t, e.Ladders[1], name)
		}
	}

	// the stretch the seconds asked step over: the door refuses in the first four blocks of a second and fills in its
	// last, the one asked
	chain, n := closingListing(t, closedAfter, 59_100, 0)
	l := chain.listings[1]
	l.printMs = (n.time+4)*1000 + 850 - 59_100
	for _, at := range []struct {
		sub    int64
		number uint64
		fills  bool
	}{{800, 22, true}, {0, 23, false}, {600, 26, false}, {800, 27, true}} {
		second := n.time + 4
		if at.number > 22 {
			second++
		}
		_, err := chain.quoteAtSub(l, 0, big.NewInt(1e18), second, n.block+at.number, at.sub)
		require.Equal(t, at.fills, err == nil, "the door in block %d", at.number)
	}
	unquoted(t, track(t, n, track(t, n, listed(t, n))), "phases 900 ms apart")
}

// A SESSION listing with no closed phase (closedAfter 0, whatever its other closed-phase settings) is served as a
// PRINT listing is: quoted as far as its print lives.
func TestTrackerServesASessionListingWithNoClosedPhase(t *testing.T) {
	for _, w := range []*big.Int{nil, sessionWord(0, 2_000)} {
		chain, n := printListing(t, 6, 8_000)
		l := chain.listings[1]
		l.session = w
		p := track(t, n, track(t, n, listed(t, n)))
		e := extraOf(t, p)
		require.NotEmpty(t, e.Ladders[0], "session word %v", w)
		require.NotEmpty(t, e.Ladders[1], "session word %v", w)
		assert.Equal(t, printEndSecond(chain, l.printMs+l.printMaxAgeMs), e.ValidUntil, "session word %v", w)
		checkWindow(t, chain, p)
	}
}

// A PRINT listing is unchanged by a session word left in its record, which the front reads only for a SESSION
// listing: the word is not read, the listing is quoted as far as its print lives, and past it not at all.
func TestTrackerQuotesAPrintListingWhateverItsSessionWord(t *testing.T) {
	chain, n := printListing(t, 0, 8_000)
	l := chain.listings[1]
	l.session = sessionWord(60, 2_000)
	p := track(t, n, track(t, n, listed(t, n)))
	e := extraOf(t, p)
	require.NotEmpty(t, e.Ladders[0])
	require.NotEmpty(t, e.Ladders[1])
	assert.Equal(t, printEndSecond(chain, l.printMs+l.printMaxAgeMs), e.ValidUntil)
	checkWindow(t, chain, p)

	l.printMs = n.time*1000 + chain.subMs - 70_000
	p = track(t, n, p)
	e = extraOf(t, p)
	assert.Empty(t, e.Ladders[0], "a print past its life")
	assert.Empty(t, e.Ladders[1], "a print past its life")
}

// A print listing's run ends at its first refusal: a door that refuses in one second and fills again later is not
// quoted past the second before the refusal.
func TestTrackerEndsAPrintRunAtItsFirstRefusal(t *testing.T) {
	chain, n := printListing(t, 0, 30_000)
	l := chain.listings[1]
	l.gapFromMs, l.gapToMs = (n.time+3)*1000, (n.time+4)*1000
	p := track(t, n, track(t, n, listed(t, n)))
	e := extraOf(t, p)
	require.NotEmpty(t, e.Ladders[0])
	assert.Equal(t, n.time+2, e.ValidUntil, "the last second before the gap")
}

// A tokenized stock's pair (its pair word's bit 15) is quoted at the door's answers alone, its checks in them. One that
// begins to refuse inside the window (a session's longest length reached, a multiplier's switch near) ends a print's
// run the second before. A listing priced by the maker's word alone is then not quoted, nor is one on Ethereum whose
// check refuses in the target block.
func TestTrackerQuotesNoStockPairPastItsChecks(t *testing.T) {
	stock := big.NewInt(1<<8 | 1<<15)
	for _, c := range []struct {
		name   string
		scopes uint8
	}{{"a print", 0}, {"the maker's word alone", 2}} {
		chain, n := printListing(t, c.scopes, 30_000)
		l := chain.listings[1]
		l.view.PairWord = stock
		p := track(t, n, track(t, n, listed(t, n)))
		require.NotEmpty(t, extraOf(t, p).Ladders[0], c.name)
		require.NotEmpty(t, extraOf(t, p).Ladders[1], c.name)
		checkWindow(t, chain, p)

		l.gapFromMs, l.gapToMs = (n.time+5)*1000, math.MaxUint64
		p = track(t, n, p)
		if c.scopes != 0 {
			unquoted(t, p, c.name)
			continue
		}
		require.NotEmpty(t, extraOf(t, p).Ladders[0], c.name)
		assert.Equal(t, n.time+4, extraOf(t, p).ValidUntil, "%s: the last second before the check turns", c.name)
		checkWindow(t, chain, p)
	}

	r := newHeadRig(t)
	l := r.chain.listings[1]
	l.view.PairWord = stock
	r.answer(0, 1)
	r.refresh()
	require.NotEmpty(t, extraOf(t, r.p).Ladders[0], "Ethereum")
	l.gapFromMs, l.gapToMs = slotTime(slotAfter(r.n.time))*1000, math.MaxUint64
	r.answer(0, 2)
	r.refresh()
	unserved(t, r.p, "Ethereum")
}

// A refresh its logs ask for does not read a block before them: a node behind them has not seen what they moved, so the
// refresh fails and the state held stands. A log the chain took back names no block it must have.
func TestTrackerFailsARefreshBehindItsLogs(t *testing.T) {
	n := trackedChain().node(t, 1234)
	p := track(t, n, listed(t, n))
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	for _, c := range []struct {
		name string
		logs []types.Log
		ok   bool
	}{
		{"at the node's block", []types.Log{{BlockNumber: 1233}, {BlockNumber: 1234}}, true},
		{"past it", []types.Log{{BlockNumber: 1234}, {BlockNumber: 1235}}, false},
		{"past it, and taken back", []types.Log{{BlockNumber: 1234}, {BlockNumber: 1235, Removed: true}}, true},
	} {
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{Logs: c.logs})
		assert.Equal(t, c.ok, err == nil, c.name)
		if c.ok {
			assert.NotEmpty(t, extraOf(t, got).Ladders[0], c.name)
		}
	}
}

// Where a print listing's probes ran outside their blocks (the node ignores their overrides), its print's life is not
// known, and it is quoted no later than the block's own second.
func TestTrackerQuotesAPrintListingWhoseLifeIsUnreadNoLaterThanItsBlock(t *testing.T) {
	_, n := printListing(t, 0, 8_000)
	n.ignoreOverrides = true
	p := track(t, n, track(t, n, listed(t, n)))
	e := extraOf(t, p)
	require.NotEmpty(t, e.Ladders[0])
	assert.Equal(t, uint64(p.Timestamp), e.ValidUntil)
}

// A listing that reads a price print is quoted only as far as that print lives on the sampled state: the window ends
// at the last second the door still fills in, its end sampled there, and the state is valid to it, no later. No
// later print is assumed.
func TestTrackerQuotesAPrintListingAsFarAsItsPrintLives(t *testing.T) {
	for _, sub := range []uint64{0, 400, 800} {
		chain := trackedChain()
		chain.subMs = sub
		l := chain.listings[1]
		l.view.Scopes = 0 // the fence kind PRINT
		l.decayPpmPerS = 100
		n := chain.node(t, 1234)
		head := n.time*1000 + sub
		// a print made 2 s before the state's block, its max age 8 s: it lives to 6 s after the block
		l.printMs, l.printMaxAgeMs = head-2_000, 8_000
		p := track(t, n, track(t, n, listed(t, n)))
		e := extraOf(t, p)
		require.NotEmpty(t, e.Ladders[0], "sub-second %d", sub)
		require.NotEmpty(t, e.Ladders[1], "sub-second %d", sub)
		// the last second whose last block still finds the print alive
		printEnd := l.printMs + l.printMaxAgeMs
		lastBlock := func(at uint64) uint64 { return chain.clockMs0 + (at*1000+999-chain.clockMs0)/200*200 }
		want := printEnd/1000 + 1
		for lastBlock(want) > printEnd {
			want--
		}
		assert.Equal(t, want, e.ValidUntil, "sub-second %d", sub)
		checkWindow(t, chain, p)

		// a print that dies in the block's own second, less than the inclusion allowance after it: not quoted
		l.printMs = head + 100 - l.printMaxAgeMs
		p = track(t, n, p)
		_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
		assert.ErrorIs(t, err, ladder.ErrStale, "sub-second %d", sub)
	}

	// where the print's life cannot be read (the node ignores overrides), no later than the block's own second
	chain := trackedChain()
	l := chain.listings[1]
	l.view.Scopes = 0
	n := chain.node(t, 1234)
	l.printMs, l.printMaxAgeMs = n.time*1000, 8_000
	n.ignoreOverrides = true
	p := track(t, n, listed(t, n))
	require.NotEmpty(t, extraOf(t, p).Ladders[0])
	assert.Equal(t, uint64(p.Timestamp), extraOf(t, p).ValidUntil)
}

// place finds the block in which the front's clock reads the latest moment no later than a given one: on Base's
// block-count clock the 200 ms block by its number, on a seconds clock the second; on any other clock none.
// moment reads a block's clock as the front does: the anchor's milliseconds where they fall in the block's second,
// else BaseTime's where they do, else the second's start; a seconds clock the second's start.
func TestClockMoment(t *testing.T) {
	u := func(v uint64) *big.Int { return new(big.Int).SetUint64(v) }
	c := frontClock{ClockMode: u(clockBlocks), ClockBlock: u(1000), ClockMs: u(5_000_000)}
	assert.Equal(t, uint64(5_000_400), c.moment(5000, 1002, nil), "the anchor places the block")
	assert.Equal(t, uint64(5_000_400), c.moment(5000, 1002, u(5_000_900)), "the anchor before BaseTime")
	assert.Equal(t, uint64(5_001_700), c.moment(5001, 1002, u(5_001_700)), "BaseTime where the anchor does not")
	assert.Equal(t, uint64(5_001_000), c.moment(5001, 1002, u(5_002_100)), "BaseTime in another second")
	assert.Equal(t, uint64(5_001_000), c.moment(5001, 1002, nil), "no BaseTime")
	assert.Equal(t, uint64(4_500), c.moment(4, 999, u(4_500)), "BaseTime for a block before the anchor")
	c.ClockMode = u(clockSeconds)
	assert.Equal(t, uint64(5_000_000), c.moment(5000, 1002, u(5_000_400)), "a seconds clock")
}

func TestClockPlace(t *testing.T) {
	u := func(v uint64) *big.Int { return new(big.Int).SetUint64(v) }
	blocks := frontClock{ClockMode: u(2), ClockBlock: u(1000), ClockMs: u(1_700_000_000_400)}
	o, ok := blocks.place(1_700_000_013_999)
	assert.True(t, ok)
	assert.Equal(t, override{time: 1_700_000_013, number: 1000 + 67}, o, "13.999 s on: the block at 13.800")
	o, ok = blocks.place(1_700_000_002_399)
	assert.True(t, ok)
	assert.Equal(t, override{time: 1_700_000_002, number: 1000 + 9}, o, "the block at 2.200, before 2.400")
	_, ok = blocks.place(1_700_000_000_399)
	assert.False(t, ok, "before the anchor")

	seconds := frontClock{ClockMode: u(0), ClockBlock: u(0), ClockMs: u(0)}
	o, ok = seconds.place(1_700_000_013_999)
	assert.True(t, ok)
	assert.Equal(t, override{time: 1_700_000_013}, o)

	for _, mode := range []uint64{1, 3} {
		_, ok = frontClock{ClockMode: u(mode), ClockBlock: u(1000), ClockMs: u(1_700_000_000_400)}.place(1_700_000_013_999)
		assert.False(t, ok, "mode %d", mode)
	}

	// Pinned on BaseTime with the count a second ahead of it: block 1100 counts 20.450, BaseTime reads 19.450. The
	// block place picks for 20.040, two 200 ms steps on (19.850), counts 20.850, in 20.040's own second, so the front
	// reads its count there and no block reads 20.040: place refuses it. 20.300's block counts 21.250, another second.
	ahead := frontClock{ClockMode: u(2), ClockBlock: u(1000), ClockMs: u(1_700_000_000_450)}
	require.False(t, ahead.pin(1_700_000_019, 1100, u(1_700_000_019_450)))
	_, ok = ahead.place(1_700_000_020_040)
	assert.False(t, ok, "the count falls in the moment's second")
	o, ok = ahead.place(1_700_000_020_300)
	assert.True(t, ok)
	assert.Equal(t, override{time: 1_700_000_020, number: 1104, baseTimeMs: 1_700_000_020_300}, o)
}

// pin reads the front's block-count clock at the state's block as PropAMMClock.read does, and tells how place puts
// later moments: on the count where the count falls in the block's second and BaseTime agrees with it or is not read
// there; on BaseTime where the count is a second or more off BaseTime's reading in the block's second, at the moment
// itself, in the chain's block by 200 ms from that reading, BaseTime's stored sub-second set to the moment's; nowhere
// where neither falls in the block's second. Where the count is off BaseTime by less than a second, the clock may step
// back.
func TestClockPin(t *testing.T) {
	u := func(v uint64) *big.Int { return new(big.Int).SetUint64(v) }
	// block 1100 counts 1_700_000_020_400 from its anchor
	clock := func() frontClock {
		return frontClock{ClockMode: u(2), ClockBlock: u(1000), ClockMs: u(1_700_000_000_400)}
	}

	onBaseTime := clock()
	assert.False(t, onBaseTime.pin(1_700_000_025, 1100, u(1_700_000_025_600)), "5.2 s off")
	o, ok := onBaseTime.place(1_700_000_030_999)
	assert.True(t, ok)
	assert.Equal(t, override{time: 1_700_000_030, number: 1100 + 26, baseTimeMs: 1_700_000_030_999}, o,
		"the last moment of second 30, in the block 26 x 200 ms after BaseTime's reading")
	o, ok = onBaseTime.place(1_700_000_025_600)
	assert.True(t, ok)
	assert.Equal(t, override{time: 1_700_000_025, number: 1100, baseTimeMs: 1_700_000_025_600}, o)
	_, ok = onBaseTime.place(1_700_000_025_599)
	assert.False(t, ok, "before the state's moment")

	for _, c := range []struct {
		sec, baseTimeMs uint64
		steps           bool
	}{
		{1_700_000_020, 1_700_000_020_400, false}, // on the count
		{1_700_000_020, 1_700_000_020_600, true},  // 200 ms ahead of it
		{1_700_000_021, 1_700_000_021_399, true},  // 999 ms ahead, the count in another second
		{1_700_000_019, 1_700_000_019_401, true},  // 999 ms behind
		{1_700_000_021, 1_700_000_021_400, false}, // a second ahead
		{1_700_000_019, 1_700_000_019_400, false}, // a second behind
	} {
		k := clock()
		assert.Equal(t, c.steps, k.pin(c.sec, 1100, u(c.baseTimeMs)), "BaseTime %d", c.baseTimeMs)
	}

	counted := clock()
	assert.False(t, counted.pin(1_700_000_020, 1100, nil), "no BaseTime: the count")
	o, ok = counted.place(1_700_000_023_999)
	assert.True(t, ok)
	assert.Equal(t, override{time: 1_700_000_023, number: 1000 + 117}, o, "on the count, as before")

	neither := clock()
	assert.False(t, neither.pin(1_700_000_025, 1100, nil))
	_, ok = neither.place(1_700_000_030_999)
	assert.False(t, ok, "the clock reads the second's start: no override places a moment")

	seconds := frontClock{ClockMode: u(0), ClockBlock: u(0), ClockMs: u(0)}
	assert.False(t, seconds.pin(1_700_000_025, 1100, u(1_700_000_025_600)), "a seconds clock never steps back")
	o, ok = seconds.place(1_700_000_030_999)
	assert.True(t, ok)
	assert.Equal(t, override{time: 1_700_000_030}, o)
}

// The door's quoteFillable finds each side's top, so the depth above the last sampled size is quoted up to
// 0.1% under it: a fill of all of it would revert once a price moved for the taker.
func TestTrackerSamplesEachSidesTop(t *testing.T) {
	chain := trackedChain()
	l := chain.listings[1]
	l.sides[0].rungs = append(l.sides[0].rungs, fakeRung{7e18, 2980, 1e12}) // top 7 WETH: no power of two of the grid
	n := chain.node(t, 1234)
	p := track(t, n, listed(t, n))
	p = track(t, n, p)
	ladder0 := extraOf(t, p).Ladders[0]
	top := ladder0[len(ladder0)-1]
	assert.Equal(t, uint64(7e18-7e18/1024), top[0].Uint64())
	want, err := l.sides[0].quote(top[0].ToBig())
	require.NoError(t, err)
	assert.Equal(t, want, top[1].ToBig())
}

// A listing whose doorView names another pool than the one listed, or another pair, is not quoted: its ladder would
// not be the listed custody's.
func TestTrackerSkipsAListingWhosePoolOrPairMoved(t *testing.T) {
	for name, move := range map[string]func(v *DoorView){
		"pool": func(v *DoorView) { v.Pool = testPoolB },
		"pair": func(v *DoorView) { v.Token1 = testPoolB },
	} {
		chain := trackedChain()
		n := chain.node(t, 1234)
		p := listed(t, n)
		move(&chain.listings[1].view)
		p = track(t, n, p)
		e := extraOf(t, p)
		assert.Empty(t, e.Ladders[0], name)
		assert.Empty(t, e.Ladders[1], name)
	}
}

func TestCollectRun(t *testing.T) {
	sizes := []*big.Int{big.NewInt(1), big.NewInt(2), big.NewInt(3), big.NewInt(4), big.NewInt(5), big.NewInt(6)}
	outs := []*big.Int{big.NewInt(0), big.NewInt(20), big.NewInt(30), big.NewInt(0), big.NewInt(50), big.NewInt(60)}

	// under the minimum, then a run, then a refusal: the run ends there, though a larger size passes again
	run, _ := collectClassedRun(sizes, outs, []bool{false, true, true, false, true, true}, nil)
	assert.Equal(t, []Point{
		{uint256.NewInt(2), uint256.NewInt(20)}, {uint256.NewInt(3), uint256.NewInt(30)},
	}, run)

	// a falling output ends the run
	outs[3] = big.NewInt(25)
	run, _ = collectClassedRun(sizes, outs, []bool{false, true, true, true, true, true}, nil)
	assert.Len(t, run, 2)

	// a success that paid nothing is no point
	run, _ = collectClassedRun(sizes[:1], []*big.Int{big.NewInt(0)}, []bool{true}, nil)
	assert.Empty(t, run)
}

// A front that does not answer clock() gives no word's end: the refresh fails rather than quote without a bound.
func TestTrackerNeedsTheFrontsClock(t *testing.T) {
	chain := trackedChain()
	n := chain.node(t, 1234)
	p := listed(t, n)
	chain.noClock = true
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	_, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	assert.ErrorIs(t, err, ErrInvalidState)
}

func TestNewPoolTrackerValidates(t *testing.T) {
	_, err := NewPoolTracker(&Config{}, nil)
	assert.ErrorIs(t, err, ErrInvalidConfig)
}

// trackWith is track under cfg.
func trackWith(t *testing.T, n *node, p entity.Pool, cfg *Config) entity.Pool {
	t.Helper()
	tr, err := NewPoolTracker(cfg, n.client())
	require.NoError(t, err)
	got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	return got
}

// approving is the test config approving the sources srcs on its front.
func approving(srcs ...common.Address) *Config {
	cfg := testConfig()
	cfg.Fronts[0].ApprovedSources = nil
	for _, s := range srcs {
		cfg.Fronts[0].ApprovedSources = append(cfg.Fronts[0].ApprovedSources, hexutil.Encode(s[:]))
	}
	return cfg
}

// storageReads is the tracker's reads of the front's storage slot, by block tag.
func storageReads(chain *fakeChain, n *node, slot common.Hash) (tags []string) {
	for _, c := range n.calls() {
		if c.to == chain.front && len(c.data) == common.HashLength && common.BytesToHash(c.data) == slot {
			tags = append(tags, c.tag)
		}
	}
	return tags
}

// sloadReads are the block tags of the front's extSloads calls the node answered that asked for slot.
func sloadReads(chain *fakeChain, n *node, slot common.Hash) (tags []string) {
	for _, c := range n.calls() {
		if c.to != chain.front || len(c.data) < 4 {
			continue
		}
		m, err := slotsABI.MethodById(c.data[:4])
		if err != nil || m.Name != "extSloads" {
			continue
		}
		args, err := m.Inputs.Unpack(c.data[4:])
		if err != nil {
			continue
		}
		if slices.Contains(args[0].([][32]byte), [32]byte(slot)) {
			tags = append(tags, c.tag)
		}
	}
	return tags
}

// unserved checks that a state quotes nothing: no ladder, no valid-until, no reserves.
func unserved(t *testing.T, p entity.Pool, msg string) {
	t.Helper()
	e := extraOf(t, p)
	assert.Empty(t, e.Ladders[0], msg)
	assert.Empty(t, e.Ladders[1], msg)
	assert.Zero(t, e.ValidUntil, msg)
	assert.Equal(t, entity.PoolReserves{"0", "0"}, p.Reserves, msg)
}

// Where a front's config names price sources, a listing that reads a price print (PRINT or SESSION; a tied listing is
// never served) is served only where every source it is bound to, its primary and its backup where it has one (record
// word 10), is one of them, each read at the state's block. Where it names none, any source a listing is bound to is
// taken. Source ids are 32 bits.
func TestTrackerServesAPrintListingOnlyOnTheSourcesNamed(t *testing.T) {
	both := new(big.Int).SetUint64(1 | 3<<32)
	reversed := new(big.Int).SetUint64(3 | 1<<32)
	for _, c := range []struct {
		name     string
		scopes   uint8
		ids      *big.Int
		approved []common.Address
		served   bool
	}{
		{"PRINT, its source approved", 0, big.NewInt(1), []common.Address{testSource}, true},
		{"SESSION, its source approved", 6, big.NewInt(1), []common.Address{testSource}, true},
		{"PRINT, none named", 0, big.NewInt(1), nil, true},
		{"SESSION, none named", 6, big.NewInt(1), nil, true},
		{"PRINT, none named, a backup beside it", 0, both, nil, true},
		{"none named and none bound", 0, nil, nil, false},
		{"none named, a source never registered", 0, big.NewInt(7), nil, false},
		{"its source another", 0, big.NewInt(2), []common.Address{testSource}, false},
		{"its backup not approved", 0, both, []common.Address{testSource}, false},
		{"its primary not approved", 0, reversed, []common.Address{testSource}, false},
		{"both approved", 0, both, []common.Address{testThird, testSource}, true},
		{"no source bound", 0, nil, []common.Address{testSource}, false},
		{"a source never registered", 0, big.NewInt(7), []common.Address{testSource}, false},
		// ids are 32 bits, and anyone may register sources until one passes 16: 65,537's low 16 bits name source 1
		{"an id past 16 bits, not approved", 0, big.NewInt(65_537), []common.Address{testSource}, false},
		{"an id past 16 bits, approved", 0, big.NewInt(65_538), []common.Address{testSource}, true},
		{"a backup id past 16 bits, not approved", 0, new(big.Int).SetUint64(1 | 65_537<<32),
			[]common.Address{testSource}, false},
	} {
		chain, n := printListing(t, c.scopes, 8_000)
		l := chain.listings[1]
		l.sourceIds = c.ids
		cfg := approving(c.approved...)
		p := trackWith(t, n, trackWith(t, n, listed(t, n), cfg), cfg)
		if c.served {
			e := extraOf(t, p)
			assert.NotEmpty(t, e.Ladders[0], c.name)
			assert.NotEmpty(t, e.Ladders[1], c.name)
		} else {
			unserved(t, p, c.name)
		}
		assert.NotEmpty(t, sloadReads(chain, n, recordSlot(1, 10)), "%s: the binding is in the head read", c.name)
		if c.ids != nil {
			for _, tag := range storageReads(chain, n, sourceEntrySlot(uint32(c.ids.Uint64()&0xffffffff))) {
				assert.Equal(t, hexutil.EncodeUint64(p.BlockNumber), tag, "%s: the entry at the state's block", c.name)
			}
		}
	}
}

// An operator may rebind a listing's sources at any time: every refresh reads the binding again, so a listing rebound
// to a source not approved is no longer quoted, and one rebound to an approved source is quoted again.
func TestTrackerReadsTheBindingOnEveryRefresh(t *testing.T) {
	chain, n := printListing(t, 0, 8_000)
	l := chain.listings[1]
	p := track(t, n, listed(t, n))
	require.NotEmpty(t, extraOf(t, p).Ladders[0])
	l.sourceIds = big.NewInt(2)
	p = track(t, n, p)
	unserved(t, p, "rebound to a source not approved")
	l.sourceIds = big.NewInt(1)
	p = track(t, n, p)
	assert.NotEmpty(t, extraOf(t, p).Ladders[0], "rebound to the approved source")
}

// A source's entry is kept once two reads entrySettled apart answered it, with no other answer between them. One answered
// once and then left unread for that long is read again, so an entry the chain took back stands for no longer than its
// next read.
func TestASourcesEntryIsKeptOnceTwoReadsAgree(t *testing.T) {
	ch, n := printListing(t, 0, 8_000)
	r := newStandRig(t, ch, n)
	right, other := ch.sources[1], ch.sources[2]
	read := func(later time.Duration, entry *big.Int) []Point {
		n.mu.Lock()
		ch.sources[1] = entry
		n.mu.Unlock()
		e, _, _ := r.refresh(later)
		return e.Ladders[0]
	}
	require.Empty(t, read(0, other), "an entry not approved")
	assert.NotEmpty(t, read(entrySettled+time.Minute, right), "read once, then again")
	assert.Empty(t, read(time.Minute, new(big.Int)), "no entry")
	assert.Empty(t, read(entrySettled, new(big.Int)), "none yet")
	assert.NotEmpty(t, read(time.Second, right), "that there is none is never kept")
	assert.Empty(t, read(time.Second, other), "none between two reads that agree")
	assert.NotEmpty(t, read(time.Second, right))
	assert.NotEmpty(t, read(entrySettled, right))
	assert.NotEmpty(t, read(time.Second, other), "kept")
}

// A node gone wrong may name a block far ahead at a time far ahead, whose state would stand until maxAge past that time.
// A state stands over an older block only where its time is no further ahead than a slot and maxAge: a builder chain's
// target block is up to a slot ahead.
func TestTrackerDropsANewerStateOfATimeFarAhead(t *testing.T) {
	n := trackedChain().node(t, 1234)
	head := int64(n.time)
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	tr.now = func() time.Time { return time.Unix(head, 0) }
	most := slotSeconds + int64(maxAge/time.Second)
	for _, c := range []struct {
		ahead int64
		block uint64
	}{{most, 9999}, {most + 1, 1234}, {86_400, 1234}} {
		p := listed(t, n)
		p.BlockNumber, p.Timestamp = 9999, head+c.ahead
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		assert.Equal(t, c.block, got.BlockNumber, "%d s ahead", c.ahead)
	}
}

// A node behind the one that answered last reads an older block, and the newer state stands, quoted or dark: a price the
// maker left does not come back, nor a listing the maker stopped. It stands for maxAge after its block and no longer,
// the age past which route finding refuses it: a pool whose block the chain left (a reorg), or that a node gone wrong
// named, is then read at the head the node has. While it stands, the time of its last read alone moves on.
func TestTrackerKeepsANewerStateOverAnOlderBlock(t *testing.T) {
	chain := trackedChain()
	n := chain.node(t, 1234)
	head := n.time
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	now := time.Unix(int64(head), 0)
	tr.now = func() time.Time { return now }
	refresh := func(p entity.Pool) entity.Pool {
		t.Helper()
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		return got
	}
	quoted := refresh(listed(t, n))
	require.NotEmpty(t, extraOf(t, quoted).Ladders[0])
	live := chain.listings[1].view.Flags
	chain.listings[1].view.Flags = 0
	n.block, n.time = 1235, head+1
	dark := refresh(quoted)
	unserved(t, dark, "stopped")
	require.Equal(t, uint64(1235), dark.BlockNumber)

	// ten blocks behind, where the listing is quoted still, then before the stop, where it is dark
	chain.listings[1].view.Flags = live
	n.block, n.time = 1225, head-9
	assert.Equal(t, dark, refresh(dark), "a stopped listing over an older quote")
	chain.listings[1].view.Flags = 0
	assert.Equal(t, quoted, refresh(quoted), "a quote over an older block")
	now = time.Unix(dark.Timestamp, 0).Add(maxAge)
	stood, want := refresh(dark), extraOf(t, dark)
	want.ReadAt = now.Unix()
	assert.Equal(t, want, extraOf(t, stood), "read again now")
	stood.Extra = dark.Extra
	assert.Equal(t, dark, stood, "for maxAge")

	now = now.Add(time.Second)
	assert.Equal(t, uint64(1225), refresh(dark).BlockNumber, "and no longer")
	n.block, n.time = 1235, head+1
	assert.Equal(t, uint64(1235), refresh(dark).BlockNumber, "the same height is read again")
}

// A listing the front retired never fills again: its state keeps the time of the last block it was live in, by which the
// service archives a pool that is done, and its refreshes stay idleRefreshEvery apart. Every other listing not quoted,
// its pool paused or its desk not approved, takes its block's time as a quoted one does.
func TestTrackerRenewsTheTimeOfALiveListingAlone(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*fakeListing, *Config)
		renews bool
	}{
		{"quoted", func(*fakeListing, *Config) {}, true},
		{"paused", func(l *fakeListing, _ *Config) { l.gapToMs = math.MaxUint64 }, true},
		{"its desk not approved", func(_ *fakeListing, cfg *Config) { cfg.ApprovedDesks = nil }, true},
		{"retired", func(l *fakeListing, _ *Config) { l.view.Flags &^= flagLive }, false},
	} {
		chain := trackedChain()
		n := chain.node(t, 1234)
		p := track(t, n, listed(t, n))
		live := int64(n.time)
		require.Equal(t, live, p.Timestamp, c.name)
		cfg := testConfig()
		c.change(chain.listings[1], cfg)
		n.block, n.time = 1235, n.time+1
		tr, err := NewPoolTracker(cfg, n.client())
		require.NoError(t, err)
		now := time.Unix(live+60, 0)
		tr.now = func() time.Time { return now }
		p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.Equal(t, uint64(1235), p.BlockNumber, c.name)
		if c.renews {
			assert.Equal(t, live+1, p.Timestamp, c.name)
			continue
		}
		unserved(t, p, c.name)
		assert.Equal(t, live, p.Timestamp, c.name)
		assert.Equal(t, now.Unix()+int64(idleRefreshEvery/time.Second), tr.NextUpdateAt(p), c.name)
	}
}

// A listing that reads no print (WORD or NONE) is served whatever the approved list, its binding not read.
func TestTrackerServesAWordListingWithNoSourceApproved(t *testing.T) {
	for _, scopes := range []uint8{2, 4} {
		chain := trackedChain()
		chain.listings[1].view.Scopes = scopes
		chain.listings[1].sourceIds = big.NewInt(2)
		n := chain.node(t, 1234)
		p := trackWith(t, n, listed(t, n), approving())
		assert.NotEmpty(t, extraOf(t, p).Ladders[0], "scopes %d", scopes)
		assert.NotEmpty(t, extraOf(t, p).Ladders[1], "scopes %d", scopes)
		assert.Empty(t, storageReads(chain, n, recordSlot(1, 10)), "scopes %d: no binding read", scopes)
	}
}

// A listing bound to a guarded entry of an approved source is served, the guard read from the entry the listing is
// bound to, the primary's and the backup's, at the state's block, and marked for its gas where the source it reads now
// is the guarded one. A tied listing is not served, though every source it is bound to is approved: its age runs from
// its print.
func TestTrackerServesAGuardedListingAndLeavesOutATiedOne(t *testing.T) {
	for _, c := range []struct {
		name    string
		scopes  uint8
		ids     uint64
		served  bool
		guarded bool
	}{
		{"PRINT on a guarded entry", 0, 4, true, true},
		{"PRINT whose backup is a guarded entry", 0, 1 | 4<<32, true, false},
		{"PRINT whose primary is a guarded entry", 0, 4 | 1<<32, true, true},
		{"SESSION with no closed phase on a guarded entry", 6, 4, true, true},
		{"PRINT on a guarded entry of a source not approved", 0, 2, false, false},
		{"tied on a guarded entry", 16, 4, false, false},
		{"tied on an entry not guarded", 16, 1, false, false},
		{"PRINT on an entry not guarded", 0, 1, true, false},
		{"SESSION with no closed phase on an entry not guarded", 6, 1, true, false},
	} {
		chain, n := printListing(t, c.scopes, 8_000)
		chain.listings[1].sourceIds = new(big.Int).SetUint64(c.ids)
		chain.holdMs = map[common.Address]int64{testSource: 400}
		p := track(t, n, track(t, n, listed(t, n)))
		if !c.served {
			unserved(t, p, c.name)
			continue
		}
		e := extraOf(t, p)
		assert.NotEmpty(t, e.Ladders[0], c.name)
		assert.NotEmpty(t, e.Ladders[1], c.name)
		checkWindow(t, chain, p)
	}
}

// guardedListing is printListing bound to the approved source's guarded entry (source 4), whose lane answers HOLD_MS
// holdMs (0: the lane does not answer).
func guardedListing(t *testing.T, holdMs int64) (*fakeChain, *node) {
	chain, n := printListing(t, 0, 8_000)
	chain.listings[1].sourceIds = big.NewInt(4)
	if holdMs != 0 {
		chain.holdMs = map[common.Address]int64{testSource: holdMs}
	}
	return chain, n
}

// A guarded source prices a fill's side at the worst print its lane still holds, and once the hold ends the side is
// priced on the kept print alone, so it pays more. A side bound by its output pays its top's bound inside the hold and
// refuses the top once the hold ends, and fills it again only as the age's drift catches up. So every size is sampled
// at every block from the state's to the first at or after the hold's end (the lane's HOLD_MS, read from the lane at
// the state's block; 2,000 ms where it cannot be read), the least output kept and a size refused at any of them
// dropped: the ladder holds in every block of the window, either side held, whenever the post that started the hold.
func TestTrackerSamplesEveryBlockOfAHold(t *testing.T) {
	for _, c := range []struct {
		name            string
		holdMs, heldFor int64 // the lane's HOLD_MS (0: not read), the hold's end after the state's moment
		dir             int
		outCap          int64
	}{
		{"a post in the state's block, the sell side held", 400, 400, 0, 5_000e6},
		{"a post in the state's block, the buy side held", 400, 400, 1, 1e18},
		{"a post a block before the state's", 400, 200, 0, 5_000e6},
		{"a 1 s hold", 1_000, 1_000, 0, 5_000e6},
		{"a lane that does not answer: 2 s", 0, 1_800, 0, 5_000e6},
	} {
		chain, n := guardedListing(t, c.holdMs)
		l := chain.listings[1]
		head := n.time*1000 + chain.subMs
		l.heldUntilMs, l.heldCutPpm[c.dir] = head+uint64(c.heldFor), 300
		l.outCap[c.dir], l.fillableUnderCap = c.outCap, true
		p := track(t, n, listed(t, n))
		e := extraOf(t, p)
		require.NotEmpty(t, e.Ladders[c.dir], c.name)
		// the top the door fills at the state's block is refused once the hold ends
		tokens := [2]common.Address{testWETH, testUSDC}
		data, err := doorABI.Pack("quoteFillable", tokens[c.dir], tokens[1-c.dir], new(big.Int).Lsh(big.NewInt(1), 100))
		require.NoError(t, err)
		ok, ret := chain.respond(fakeDoorOf(chain.factory, 1), data, n.time, 1234, -1)
		require.True(t, ok, c.name)
		vals, err := doorABI.Methods["quoteFillable"].Outputs.Unpack(ret)
		require.NoError(t, err)
		fillable := vals[0].(*big.Int)
		after := head + uint64(c.heldFor)
		_, err = chain.quoteAt(l, c.dir, fillable, after/1000, 1234+uint64(c.heldFor)/200)
		require.Error(t, err, "%s: the top is refused once the hold ends", c.name)
		for _, pt := range e.Ladders[c.dir] {
			assert.Less(t, pt[0].ToBig().Cmp(fillable), 0, "%s: the top is no point", c.name)
		}
		checkWindow(t, chain, p)
		// the lane's hold is read at the state's block
		sel := hexutil.Encode(laneABI.Methods["HOLD_MS"].ID)
		var reads []string
		for _, call := range n.calls() {
			if call.to == testSource && len(call.data) >= 4 && hexutil.Encode(call.data[:4]) == sel {
				reads = append(reads, call.tag)
			}
		}
		assert.NotEmpty(t, reads, c.name)
		for _, tag := range reads {
			assert.Equal(t, hexutil.EncodeUint64(1234), tag, "%s: HOLD_MS at the state's block", c.name)
		}
	}
}

// Where the node takes block overrides and ignores them, no block of a hold is sampled and a guarded listing is not
// quoted. The same listing on an entry not guarded keeps its ladder, quoted no later than its bounds.
func TestTrackerWithoutOverridesLeavesOutAGuardedListing(t *testing.T) {
	chain, n := guardedListing(t, 400)
	n.ignoreOverrides = true
	unserved(t, track(t, n, track(t, n, listed(t, n))), "a node that ignores overrides")
	chain.listings[1].sourceIds = big.NewInt(1)
	assert.NotEmpty(t, extraOf(t, track(t, n, listed(t, n))).Ladders[0], "unguarded")
}

// A lane may answer any HOLD_MS. A hold longer than a stored lane of ours keeps is not sampled block after block: its
// listing is not quoted, and its refresh costs the node no more than one of the longest hold that is.
func TestTrackerLeavesOutALongHold(t *testing.T) {
	calls := func(holdMs int64) (*node, entity.Pool, int) {
		_, n := guardedListing(t, holdMs)
		l := listed(t, n)
		before := len(n.calls())
		p := track(t, n, l)
		return n, p, len(n.calls()) - before
	}
	_, p, longest := calls(defaultHoldMs)
	require.NotEmpty(t, extraOf(t, p).Ladders[0], "the longest hold of ours")
	for _, holdMs := range []int64{defaultHoldMs + 1, 1 << 62} {
		_, p, asked := calls(holdMs)
		unserved(t, p, fmt.Sprintf("a hold of %d ms", holdMs))
		assert.LessOrEqual(t, asked, longest, "a hold of %d ms", holdMs)
	}
}

// On a seconds clock every second from the state's to the first at or after the hold's end is sampled: a guarded
// listing whose lane holds for 2,000 ms, the hold ending one or two seconds after the state's, keeps its ladder, the
// top it fills inside the hold dropped where the hold's end refuses it, and the ladder holds in every second of its
// window.
func TestTrackerSamplesAHoldOnASecondsClock(t *testing.T) {
	for _, heldFor := range []uint64{1_000, 2_000} {
		chain := trackedChain()
		chain.clockMode = 0
		l := chain.listings[1]
		l.view.Scopes = 0
		l.sourceIds = big.NewInt(4)
		chain.holdMs = map[common.Address]int64{testSource: 2_000}
		l.decayPpmPerS = 20
		n := chain.node(t, 1234)
		l.view.Word = testWord(int64(n.time*1000), 30)
		l.printMs, l.printMaxAgeMs = n.time*1000-1_000, 20_000
		l.heldUntilMs, l.heldCutPpm[0] = n.time*1000+heldFor, 300
		l.outCap[0], l.fillableUnderCap = 5_000e6, true
		p := track(t, n, listed(t, n))
		e := extraOf(t, p)
		require.NotEmpty(t, e.Ladders[0], "held for %d ms", heldFor)
		require.Greater(t, e.ValidUntil, uint64(p.Timestamp)+2, "held for %d ms: the window runs past the hold",
			heldFor)
		checkWindow(t, chain, p)
	}
}

// A hold that ends in the window's last second is sampled there too: the print lives to the second after the state's,
// the hold ends 400 ms after the state's moment, and the top the door fills inside the hold is refused only in the
// first block after it, the side's drift bringing it back under its bound later in that second.
func TestTrackerSamplesAHoldEndingInTheWindowsLastSecond(t *testing.T) {
	chain := trackedChain()
	chain.subMs = 800
	l := chain.listings[1]
	l.view.Scopes = 0
	l.sourceIds = big.NewInt(4)
	chain.holdMs = map[common.Address]int64{testSource: 400}
	l.decayPpmPerS = 600
	n := chain.node(t, 1234)
	head := n.time*1000 + chain.subMs
	l.view.Word = testWord(int64(head), 30)
	// the print dies after T+1.900: the last block of T+1 (T+1.800) fills, T+2's does not
	l.printMs, l.printMaxAgeMs = head-1_000, 1_000+1_100
	l.heldUntilMs, l.heldCutPpm[0] = head+400, 300
	l.outCap[0], l.fillableUnderCap = 5_000e6, true
	p := track(t, n, listed(t, n))
	e := extraOf(t, p)
	require.NotEmpty(t, e.Ladders[0])
	require.Equal(t, uint64(p.Timestamp)+1, e.ValidUntil, "the print lives to the next second")
	checkWindow(t, chain, p)
}

// A hold that ends one block after the state's (a post a block before it) refuses the side's top only in that first
// block after the hold, the drift bringing it under its bound again a block later: that block is sampled, and the top
// is no point.
func TestTrackerDropsATopRefusedOnlyInTheHoldsFirstBlock(t *testing.T) {
	chain, n := guardedListing(t, 400)
	l := chain.listings[1]
	l.decayPpmPerS = 1_000
	head := n.time*1000 + chain.subMs
	l.view.Word = testWord(int64(head), 30)
	l.heldUntilMs, l.heldCutPpm[0] = head+200, 300
	l.outCap[0], l.fillableUnderCap = 5_000e6, true
	p := track(t, n, listed(t, n))
	e := extraOf(t, p)
	require.NotEmpty(t, e.Ladders[0])
	checkWindow(t, chain, p)
}

// A listing bound to guarded entries on two lanes whose holds differ samples the longer hold, whichever lane is the
// primary.
func TestTrackerSamplesTheLongerHoldOfTwoLanes(t *testing.T) {
	for _, ids := range []uint64{4 | 5<<32, 5 | 4<<32} {
		chain, n := guardedListing(t, 400)
		chain.sources[5] = testEntry(testThird, true)
		chain.holdMs[testThird] = 1_000
		l := chain.listings[1]
		l.sourceIds = new(big.Int).SetUint64(ids)
		l.decayPpmPerS = 20
		head := n.time*1000 + chain.subMs
		l.heldUntilMs, l.heldCutPpm[0] = head+1_000, 300
		l.outCap[0], l.fillableUnderCap = 5_000e6, true
		p := trackWith(t, n, listed(t, n), approving(testSource, testThird))
		e := extraOf(t, p)
		require.NotEmpty(t, e.Ladders[0], "ids %x", ids)
		checkWindow(t, chain, p)
	}
}

// Where the count is a second or more off BaseTime, the front reads BaseTime in every block, and a block may store any
// sub-second: a moment inside a hold, up to the last before it ends, is no 200 ms step from the state's, so the blocks
// of a hold cannot all be sampled. A guarded listing is not quoted there, whatever the sub-second of the state's block
// and whether or not a print is held; the same listing on an entry not guarded is quoted and holds for its window.
func TestTrackerOnBaseTimeLeavesOutAGuardedListing(t *testing.T) {
	for _, sub := range []uint64{0, 200, 400, 600, 800} {
		for _, guarded := range []bool{true, false} {
			chain := trackedChain()
			chain.subMs = sub
			l := chain.listings[1]
			l.view.Scopes = 0
			l.sourceIds = big.NewInt(1)
			chain.holdMs = map[common.Address]int64{testSource: 400}
			l.decayPpmPerS = 100
			n := chain.node(t, 1234)
			head := n.time*1000 + chain.subMs
			chain.clockBlock0 = 1234 - 50
			chain.clockMs0 = head - 5_000 - 50*200
			l.view.Word = testWord(int64(head), 30)
			l.printMs, l.printMaxAgeMs = head-1_000, 20_000
			if guarded {
				// the hold cuts more than the whole window's drift, so the window's end does not bound it
				l.sourceIds = big.NewInt(4)
				l.heldUntilMs, l.heldCutPpm = head+400, [2]int64{3_000, 3_000}
			}
			p := track(t, n, track(t, n, listed(t, n)))
			if guarded {
				unserved(t, p, fmt.Sprintf("guarded, the state's block at sub-second %d", sub))
				continue
			}
			e := extraOf(t, p)
			require.NotEmpty(t, e.Ladders[0], "not guarded, sub-second %d", sub)
			require.NotEmpty(t, e.Ladders[1], "not guarded, sub-second %d", sub)
			checkWindow(t, chain, p)
		}
	}
}

// offCount is the tracked chain with an aging listing whose front's count, anchored 50 blocks before the head, is
// offMs off BaseTime's reading at the head (T.400).
func offCount(t *testing.T, offMs int64) (*fakeChain, *node) {
	chain := trackedChain()
	l := chain.listings[1]
	l.decayPpmPerS = 100
	n := chain.node(t, 1234)
	chain.clockBlock0 = 1234 - 50
	chain.clockMs0 = uint64(int64(n.time*1000+chain.subMs)+offMs) - 50*200
	return chain, n
}

// On Base's block-count clock, where the count is off BaseTime by less than a second, the front reads the count in the
// blocks where it falls in the block's second and BaseTime in the others, so its clock may read earlier at a later
// block: no few samples bound what the door pays over the state's window, and the listing is not quoted.
func TestTrackerLeavesOutAListingWhoseClockMayStepBack(t *testing.T) {
	for _, off := range []int64{-999, -400, -200, -1, 1, 200, 600, 999} {
		_, n := offCount(t, off)
		p := track(t, n, track(t, n, listed(t, n)))
		unserved(t, p, fmt.Sprintf("count off by %d ms", off))

		// a PRINT listing on an approved source, its print fresh, is left out too
		chain, n := offCount(t, off)
		l := chain.listings[1]
		l.view.Scopes = 0
		l.printMs, l.printMaxAgeMs = n.time*1000+chain.subMs-1_000, 8_000
		p = track(t, n, track(t, n, listed(t, n)))
		unserved(t, p, fmt.Sprintf("a PRINT listing, count off by %d ms", off))
	}
}

// Where the count is a second or more off BaseTime, the front reads BaseTime in every block: each sample is placed on
// BaseTime, the block override setting the second and BaseTime's stored sub-second set by a state override, the
// window's end at the last moment of its last second (999 ms), which no fill in that second is older than. The ladder
// holds for every fill of the window, on Base's 200 ms blocks and at the last moment of every second.
func TestTrackerOnACountOffBaseTimeSamplesOnBaseTime(t *testing.T) {
	for _, off := range []int64{-1_000, 1_000, -1_100, 1_300, -5_000, 18_200} {
		chain, n := offCount(t, off)
		p := track(t, n, track(t, n, listed(t, n)))
		e := extraOf(t, p)
		require.NotEmpty(t, e.Ladders[0], "count off by %d ms", off)
		require.NotEmpty(t, e.Ladders[1], "count off by %d ms", off)
		assert.Equal(t, uint64(p.Timestamp)+uint64(maxAge/time.Second)+e.Allowance, e.ValidUntil,
			"count off by %d ms: valid to the sampled window's end", off)
		checkWindow(t, chain, p)
		last := false
		for _, c := range n.calls() {
			if len(c.data) >= 4 && hexutil.Encode(c.data[:4]) == "0xb6466384" && c.at == e.ValidUntil {
				last = last || c.sub == 999
				nowMs, _ := chain.clockAtSub(c.at, c.number, c.sub)
				assert.Equal(t, c.at*1000+uint64(c.sub), nowMs, "count off by %d ms: the front reads BaseTime", off)
			}
		}
		assert.True(t, last, "count off by %d ms: the window's end sampled at its last moment", off)
	}
}

// Where the count is BaseTime's reading at the state's block, the samples are placed on the count, by the block's
// number, with no state override, as before; the ladder holds for its window.
func TestTrackerOnACountOnBaseTimeSamplesOnTheCount(t *testing.T) {
	chain, n := offCount(t, 0)
	p := track(t, n, track(t, n, listed(t, n)))
	require.NotEmpty(t, extraOf(t, p).Ladders[0])
	checkWindow(t, chain, p)
	for _, c := range n.calls() {
		assert.Equal(t, int64(-1), c.sub, "no state override")
	}
}

// The chain's millisecond-time contract is the front's config field, required where the front's clock counts blocks:
// a block-count front with none named, on a chain without a default, fails the refresh, and one with another named reads
// and overrides that one. A seconds clock needs none.
func TestTrackerReadsTheConfiguredBaseTime(t *testing.T) {
	none := testConfig()
	none.ChainID = valueobject.ChainIDArbitrumOne
	none.Fronts[0].BaseTime = ""
	chain := trackedChain()
	n := chain.node(t, 1234)
	tr, err := NewPoolTracker(none, n.client())
	require.NoError(t, err)
	_, err = tr.GetNewPoolState(context.Background(), listed(t, n), pool.GetNewPoolStateParams{})
	assert.ErrorIs(t, err, ErrInvalidConfig, "a block-count front names no BaseTime")

	seconds := trackedChain()
	seconds.clockMode = 0
	n = seconds.node(t, 1234)
	assert.NotEmpty(t, extraOf(t, trackWith(t, n, listed(t, n), none)).Ladders[0], "a seconds clock needs none")

	other := common.HexToAddress("0x420000000000000000000000000000000000003a")
	chain, n = offCount(t, -5_000)
	chain.baseTime, n.baseTime = other, other
	cfg := testConfig()
	cfg.Fronts[0].BaseTime = hexutil.Encode(other[:])
	p := trackWith(t, n, trackWith(t, n, listed(t, n), cfg), cfg)
	require.NotEmpty(t, extraOf(t, p).Ladders[0])
	checkWindow(t, chain, p)
	var read, set int
	for _, c := range n.calls() {
		if c.to == other {
			read++
		}
		if c.sub >= 0 {
			set++
		}
	}
	assert.NotZero(t, read, "the configured BaseTime is read")
	assert.NotZero(t, set, "and its sub-second set by the samples' state overrides")
}

// Where a front's config names implementations, it is quoted only while its proxy runs one of them, read from the
// proxy's ERC-1967 slot at the state's block (in the head read's extSloads, else by a storage read). Where it names
// none, any is taken, so an upgrade asks for no setting. A slot the node and the front do not answer quotes nothing: a
// WORD listing, a PRINT listing and a SESSION listing with no closed phase.
func TestTrackerQuotesOnlyAnImplementationNamed(t *testing.T) {
	type kase struct {
		name   string
		impl   common.Address
		any    bool // the config names none
		refuse bool
		served bool
	}
	other := common.HexToAddress("0x6000000000000000000000000000000000000002")
	var cases []kase
	for _, kind := range []string{"WORD", "PRINT", "SESSION"} {
		cases = append(cases,
			kase{kind + ", the implementation named", testImpl, false, false, true},
			kase{kind + ", another implementation", other, false, false, false},
			kase{kind + ", another implementation, none named", other, true, false, true},
			kase{kind + ", the slot unread", testImpl, false, true, false},
			kase{kind + ", the slot unread, none named", testImpl, true, true, false})
	}
	for _, c := range cases {
		chain := trackedChain()
		n := chain.node(t, 1234)
		switch {
		case strings.HasPrefix(c.name, "PRINT"):
			chain, n = printListing(t, 0, 8_000)
		case strings.HasPrefix(c.name, "SESSION"):
			chain, n = printListing(t, 6, 8_000)
		}
		chain.impl = c.impl
		// listed while the front still answers its storage: the lister reads its desks' listings from it
		l := listed(t, n)
		if c.refuse {
			n.refuseSlot, chain.noSloads = testImplSlot, true
		}
		cfg := testConfig()
		if c.any {
			cfg.Fronts[0].Implementations = nil
		}
		p := trackWith(t, n, trackWith(t, n, l, cfg), cfg)
		if c.served {
			assert.NotEmpty(t, extraOf(t, p).Ladders[0], c.name)
			assert.NotEmpty(t, extraOf(t, p).Ladders[1], c.name)
		} else {
			unserved(t, p, c.name)
		}
		// a storage read pinned to the state's block, or the head read's extSloads, in the multicall that names that
		// block (at the head, "latest" there)
		stored, sloaded := storageReads(chain, n, testImplSlot), sloadReads(chain, n, testImplSlot)
		assert.NotEmpty(t, append(stored, sloaded...), "%s: the implementation is read", c.name)
		for _, tag := range stored {
			assert.Equal(t, hexutil.EncodeUint64(p.BlockNumber), tag, "%s: at the state's block", c.name)
		}
		for _, tag := range sloaded {
			assert.Contains(t, []string{"latest", hexutil.EncodeUint64(p.BlockNumber)}, tag, "%s: at the state's block",
				c.name)
		}
	}
}

// On a front read at the head (Base, a storage build) a listing whose tip cap is 0 stands no word, so it quotes
// nothing until a cap is set, which waits the listing's delay: with no ladder it is idle, refreshed on the idle
// schedule. The same listing with a cap is not idle, its next word a refresh away.
func TestHeadReadCapZeroWithNoLadderIsIdle(t *testing.T) {
	chain := trackedChain()
	l := chain.listings[1]
	l.shrinkAt, l.shrinkTo = 1, 0 // the door refuses every size
	l.view.TipCap = 0
	n := chain.node(t, 900)
	p := listed(t, n)
	e := extraOf(t, track(t, n, p))
	assert.Empty(t, e.Ladders[0])
	assert.Zero(t, e.TipCapWei)
	assert.True(t, e.Idle, "cap 0 and no ladder")

	l.view.TipCap = 0x8001
	e = extraOf(t, track(t, n, p))
	assert.Empty(t, e.Ladders[0])
	assert.False(t, e.Idle, "a cap, and no ladder this block")

	l.view.TipCap, l.shrinkAt = 0, 0
	e = extraOf(t, track(t, n, p))
	assert.NotEmpty(t, e.Ladders[0])
	assert.False(t, e.Idle, "a ladder is never idle")
}
