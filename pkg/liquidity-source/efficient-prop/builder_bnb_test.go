package efficientprop

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/rpc"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// bnbChain is the tracked listing on a front of BNB Chain's builder build: the same desk code as Ethereum's, its clock
// the millisecond precompile's mode (3) with a 999 ms age slack, as BNB Chain's build is set up, and every listing's
// tip cap at BNB Chain's default floor, 0.1 gwei. Its levels lose 100 ppm a second of age, so a later second pays
// less.
func bnbChain() *fakeChain {
	chain := ethChain()
	chain.clockMode, chain.ageSlackMs, chain.laneKind = clockPrecompile, 999, 2
	for _, l := range chain.listings {
		l.view.TipCap = 0x8001
	}
	chain.listings[1].decayPpmPerS = 100
	return chain
}

// bnbPrecompile is how a test BNB Chain node's millisecond precompile (0x70, BEP-706) answers.
type bnbPrecompile uint8

const (
	// precompileSilent: 0x70 answers empty data, as before BEP-706 or on a local fork without the precompile.
	precompileSilent bnbPrecompile = iota
	// precompileBEP706: live BSC geth BEP-706 behavior — answers headMs at the pinned head when no prevRandao override
	// is set, and at*1000 + prevRandao (0 when prevRandao is omitted) under a block override.
	precompileBEP706
	// precompileIgnoresRandao: a broken node whose eth_call block override ignores prevRandao and answers at*1000.
	precompileIgnoresRandao
	// precompileHeadMismatch: a broken node whose 0x70 at the head disagrees with the header's milliTimestamp.
	precompileHeadMismatch
	// precompileHeadCrossSecondMismatch: a broken node whose header carries milliTimestamp from another second while
	// 0x70 answers in the head's second.
	precompileHeadCrossSecondMismatch
	// precompileWrongSecond: a broken node whose 0x70 answers outside the block's own unix second.
	precompileWrongSecond
	// precompileReverts: 0x70 reverts (inner tryAggregate failure; PropAMMClock falls back to seal, tracker refuses).
	precompileReverts
	// precompileShort: 0x70 answers 16 bytes (< 32 bytes; PropAMMClock falls back to seal, tracker refuses).
	precompileShort
	// precompileShort31: 0x70 answers 31 bytes (< 32 bytes; PropAMMClock falls back to seal, tracker refuses).
	precompileShort31
	// precompileOverlong: 0x70 answers 64 bytes at the head and 32 bytes under override (tracker requires exact 32 B).
	precompileOverlong
	// precompileOverrideReverts: 0x70 answers valid 32 B at the head, then reverts under block overrides.
	precompileOverrideReverts
	// precompileOverrideShort: 0x70 answers valid 32 B at the head, then answers short (< 32 B) under block overrides.
	precompileOverrideShort
	// precompileOverrideOverlong: 0x70 answers valid 32 B at the head, then answers 64 B under block overrides.
	precompileOverrideOverlong
)

// bnbNode is the chain behind a BNB Chain node at block, whose head's milliseconds are headMs, which its block answer
// gives where ms is set (milliTimestamp). Its millisecond precompile answers nothing unless answers is set, when it
// answers as live BSC geth's BEP-706 precompile does (headMs at the head, at*1000 + prevRandao under a block override).
func bnbNode(t *testing.T, chain *fakeChain, block, headMs uint64, ms bool, answers *bool) *node {
	mode := precompileSilent
	if answers != nil && *answers {
		mode = precompileBEP706
	}
	return bnbNodeMode(t, chain, block, headMs, ms, &mode)
}

func bnbNodeMode(t *testing.T, chain *fakeChain, block, headMs uint64, ms bool, mode *bnbPrecompile) *node {
	n := chain.node(t, block)
	n.time = headMs / 1000
	if ms {
		n.ms = headMs
	}
	if mode != nil && *mode == precompileHeadCrossSecondMismatch {
		n.ms = (headMs/1000+1)*1000 + 200
	}
	chain.precompile = func(at, number uint64, randao int64) (bool, []byte) {
		m := precompileSilent
		if mode != nil {
			m = *mode
		}
		pack := func(v uint64) (bool, []byte) {
			return true, packOut(baseTimeABI, "timestampMs", new(big.Int).SetUint64(v))
		}
		atHead := number == block && randao < 0 && at == headMs/1000
		sub := uint64(0)
		if randao >= 0 {
			sub = uint64(randao)
		}
		switch m {
		case precompileBEP706, precompileHeadCrossSecondMismatch:
			if atHead {
				return pack(headMs)
			}
			return pack(at*1000 + sub)
		case precompileIgnoresRandao:
			if atHead {
				return pack(headMs)
			}
			return pack(at * 1000)
		case precompileHeadMismatch:
			if atHead {
				return pack(headMs/1000*1000 + (headMs%1000+500)%1000)
			}
			return pack(at*1000 + sub)
		case precompileWrongSecond:
			return pack((at + 1) * 1000)
		case precompileReverts:
			return false, nil
		case precompileShort:
			_, b := pack(at*1000 + sub)
			return true, b[16:]
		case precompileShort31:
			_, b := pack(at*1000 + sub)
			return true, b[1:]
		case precompileOverlong:
			if atHead {
				_, b := pack(headMs)
				return true, append(b, make([]byte, common.HashLength)...)
			}
			return pack(at*1000 + sub)
		case precompileOverrideReverts:
			if atHead {
				return pack(headMs)
			}
			return false, nil
		case precompileOverrideShort:
			if atHead {
				return pack(headMs)
			}
			_, b := pack(at*1000 + sub)
			return true, b[12:]
		case precompileOverrideOverlong:
			if atHead {
				return pack(headMs)
			}
			_, b := pack(at*1000 + sub)
			return true, append(b, make([]byte, common.HashLength)...)
		default:
			return true, nil
		}
	}
	n.respondCall = chain.builderRespondAt
	return n
}

// bnbConfig is the test front on BNB Chain, read through the /state server at url, its test listings 1 and 4 with gas
// of their own, its /state timeout the chain's.
func bnbConfig(url string) *Config {
	cfg := ethConfig(url)
	cfg.ChainID = valueobject.ChainIDBSC
	cfg.Fronts[0].Titan.Timeout = 0
	return cfg
}

// bnbSecond is BNB Chain's lastSecond: the last whole second wholly at or before unix millisecond ms.
func bnbSecond(ms uint64) uint64 {
	return builderClocks[valueobject.ChainIDBSC].lastSecond(ms)
}

// msCalls is how many calls the node answered to the millisecond precompile.
func msCalls(n *node) int {
	k := 0
	for _, c := range n.calls() {
		if c.to == msPrecompile {
			k++
		}
	}
	return k
}

// On BNB Chain a /state answer's slot is its block number, and names no second: the target block, the head's next, is
// at the head's milliseconds (the node's milliTimestamp) plus one 450 ms block. The refresh samples the door there,
// at that block's second, and a second later too, a block that comes late, each size keeping its lower output. The
// state holds the target block's time in ms, and route finding quotes it for ten seconds more, less 100 ms (BNB Chain's
// allowance): a route search works on a state some seconds old, by when BNB Chain is many blocks on.
func TestBNBSamplesTheTargetBlockAtTheHeadsMillisecondsPlusOneBlock(t *testing.T) {
	chain := bnbChain()
	// the head's second is five after the wall clock's, so the state's end less the allowance, now+1.050, comes 5.051
	// to 6.050 s after the clock is read, whatever its moment in the second: the simulator's stale check below, the one
	// check that reads the wall clock, has over five seconds, clear of a loaded CI runner (one second wasn't: 30 Nov)
	now := uint64(time.Now().Unix()) + 5
	headMs := now*1000 + 700
	targetMs := headMs + 450 // in the second after the head's
	n := bnbNode(t, chain, 1234, headMs, true, nil)
	st := newStateServer(t)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := bnbConfig(st.URL)
	p := ethListed(t, n, cfg)
	before := len(n.calls())

	got := ethTrack(t, n, cfg, p)
	e := extraOf(t, got)
	assert.True(t, e.Builder)
	assert.Equal(t, uint64(1234), got.BlockNumber)
	assert.Equal(t, int64(now+1), got.Timestamp, "the target block's second")
	assert.Equal(t, targetMs, e.ValidUntilMs, "the target block's time, ms")
	assert.Equal(t, uint64(100), e.AllowanceMs, "BNB Chain's allowance")
	assert.Equal(t, now, e.ValidUntil, "the last second wholly before the end, now+1.050")
	assert.Equal(t, bnbSecond(targetMs-100), e.ValidUntil)
	assert.Equal(t, uint64(100_000_000), e.TipCapWei)
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	assert.True(t, sim.validAtMs(targetMs+9_900), "ten seconds past the target block, less the allowance")
	assert.False(t, sim.validAtMs(targetMs+9_901))

	seconds := map[uint64]int{}
	for _, q := range quotesAfter(n, before) {
		assert.Equal(t, uint64(1235), q.number, "no quote outside the target block")
		seconds[q.at]++
	}
	assert.Positive(t, seconds[now+1], "the target block's second")
	assert.Positive(t, seconds[now+2], "the second after, where the block comes late")
	assert.Len(t, seconds, 2)
	l := chain.listings[1]
	for dir := range 2 {
		require.NotEmpty(t, e.Ladders[dir], "direction %d", dir)
		for _, pt := range e.Ladders[dir] {
			on, err := chain.quoteAt(l, dir, pt[0].ToBig(), now+1, 1235)
			require.NoError(t, err)
			late, err := chain.quoteAt(l, dir, pt[0].ToBig(), now+2, 1235)
			require.NoError(t, err)
			assert.Equal(t, minBig(on, late), pt[1].ToBig(), "the lower of the two seconds")
		}
	}
	assert.Positive(t, msCalls(n), "the precompile is read beside the head read")
}

// A node that gives no milliseconds leaves the head at the start of its second: the target block is taken 450 ms
// after it, earlier than it may be, so the state ends no later than it would, and the late sample covers the second
// after.
func TestBNBHeadWithoutMillisecondsStartsAtItsSecond(t *testing.T) {
	chain := bnbChain()
	now := uint64(time.Now().Unix())
	n := bnbNode(t, chain, 1234, now*1000+700, false, nil)
	st := newStateServer(t)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := bnbConfig(st.URL)
	e := extraOf(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)))
	require.NotEmpty(t, e.Ladders[0])
	assert.Equal(t, now*1000+450, e.ValidUntilMs)
	assert.Equal(t, now-1, e.ValidUntil, "the end, now.350, is inside second now")
}

// An answer is for the head's next block alone, and its slot, where it names one, is that block's number: an answer
// for another block, or whose slot is another number (a beacon slot), quotes nothing.
func TestBNBAnswerMustBeTheHeadsNextBlock(t *testing.T) {
	now := uint64(time.Now().Unix())
	for _, c := range []struct {
		name         string
		slot, number uint64
		quoted       bool
	}{
		{"the slot is the block", 1235, 1235, true},
		{"no slot", 0, 1235, true},
		{"a beacon slot", slotAfter(now), 1235, false},
		{"the head's block", 1234, 1234, false},
		{"two blocks ahead", 1236, 1236, false},
	} {
		chain := bnbChain()
		n := bnbNode(t, chain, 1234, now*1000+100, true, nil)
		st := newStateServer(t)
		st.set(c.slot, c.number, map[common.Address]*big.Int{testCellA: deskSlot0(c.number, false)})
		cfg := bnbConfig(st.URL)
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		if c.quoted {
			assert.NotEmpty(t, extraOf(t, got).Ladders[0], c.name)
		} else {
			unserved(t, got, c.name)
		}
	}
}

// BNB Chain's front reads the millisecond precompile (mode 3, BEP-706): before the precompile activates (or on a local
// fork where 0x70 answers nothing) the front falls back to the block's second plus ageSlackMs; once 0x70 answers, the
// tracker places the target, late ((T+1).999) and carried blocks' exact sub-second milliseconds via eth_call block
// override prevRandao and verifies 0x70 both at the head and in each overridden block. While PropAMMClock.sol falls
// back to (block.timestamp*1000, exact=false) when 0x70 reverts, answers short or answers another second, the tracker
// fails closed (refusing to quote under mismatched slack) whenever 0x70 reverts, answers non-32-byte data, ignores
// prevRandao, disagrees with milliTimestamp (same second or across seconds), or answers outside the block's second. A
// front on the seal clock (mode 0) is quoted whatever 0x70 answers, and Ethereum's reads never call 0x70.
func TestBNBPrecompileModeGates(t *testing.T) {
	now := uint64(time.Now().Unix())
	for _, c := range []struct {
		name         string
		mode         uint64
		prec         bnbPrecompile
		quoted       bool
		contractFill bool
	}{
		{"mode 3, no precompile (silent fallback)", clockPrecompile, precompileSilent, true, true},
		{"mode 3, the precompile answers (BEP-706)", clockPrecompile, precompileBEP706, true, true},
		{"mode 3, the precompile ignores prevRandao", clockPrecompile, precompileIgnoresRandao, false, true},
		{"mode 3, the precompile disagrees with milliTimestamp at head", clockPrecompile, precompileHeadMismatch, false, true},
		{"mode 3, the precompile disagrees with milliTimestamp across seconds", clockPrecompile, precompileHeadCrossSecondMismatch, false, true},
		{"mode 3, the precompile answers outside the block's second", clockPrecompile, precompileWrongSecond, false, true},
		{"mode 3, the precompile reverts at head", clockPrecompile, precompileReverts, false, true},
		{"mode 3, the precompile answers short (16 bytes) at head", clockPrecompile, precompileShort, false, true},
		{"mode 3, the precompile answers short (31 bytes) at head", clockPrecompile, precompileShort31, false, true},
		{"mode 3, the precompile answers overlong (64 bytes) at head", clockPrecompile, precompileOverlong, false, true},
		{"mode 3, the precompile reverts under block override", clockPrecompile, precompileOverrideReverts, false, true},
		{"mode 3, the precompile answers short under block override", clockPrecompile, precompileOverrideShort, false, true},
		{"mode 3, the precompile answers overlong under block override", clockPrecompile, precompileOverrideOverlong, false, true},
		{"mode 0, the precompile answers", clockSeconds, precompileBEP706, true, true},
		{"mode 0, the precompile ignores prevRandao", clockSeconds, precompileIgnoresRandao, true, true},
		{"mode 0, the precompile reverts", clockSeconds, precompileReverts, true, true},
		{"mode 0, the precompile answers short", clockSeconds, precompileShort, true, true},
		{"a block-count clock", clockBlocks, precompileSilent, false, false},
	} {
		chain := bnbChain()
		chain.clockMode = c.mode
		prec := c.prec
		headMs := now*1000 + 100
		n := bnbNodeMode(t, chain, 1234, headMs, true, &prec)
		st := newStateServer(t)
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		cfg := bnbConfig(st.URL)
		if c.contractFill {
			out, err := chain.quoteAtMs(chain.listings[1], 0, big.NewInt(1e18), headMs+450, 1235)
			require.NoError(t, err, "%s: PropAMMClock fallback still quotes on-chain", c.name)
			require.Positive(t, out.Sign(), c.name)
		}
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		if c.quoted {
			assert.NotEmpty(t, extraOf(t, got).Ladders[0], c.name)
		} else {
			unserved(t, got, c.name)
		}
	}

	chain := ethChain()
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := ethConfig(st.URL)
	p := ethListed(t, n, cfg)
	require.NotEmpty(t, extraOf(t, ethTrack(t, n, cfg, p)).Ladders[0])
	assert.Zero(t, msCalls(n), "Ethereum's reads never call the precompile")
	// a front in the precompile's mode on a chain that has none is not quoted: nothing reads what its clock reads
	chain.clockMode = clockPrecompile
	unserved(t, ethTrack(t, n, cfg, p), "the precompile's mode on Ethereum")
}

// On live BNB Chain (BEP-706), 0x70 answers the block's exact millisecond timestamp, and eth_call block overrides set
// the sub-second remainder (0..999) through prevRandao. Verify exact sub-second placement across target, late (+1 s)
// and carried (+450 ms) blocks (no 999 ms seal slack added when 0x70 answers), whole-second .000 boundaries
// (prevRandao explicitly set to 0), and headers stripped of milliTimestamp (headMs recovered from 0x70 at the head).
func TestBNBPlacesPrecompileSubSecondThroughPrevRandao(t *testing.T) {
	now := uint64(time.Now().Unix()) + 5
	yes := true

	t.Run("sub-second target, late and carried blocks", func(t *testing.T) {
		chain := bnbChain()
		l := chain.listings[1]
		l.view.Scopes = 2 | 8
		headMs := now*1000 + 700
		targetMs := headMs + 450               // (now+1).150 -> prevRandao 150
		lateMs := (targetMs/1000+1)*1000 + 999 // (now+2).999 -> prevRandao 999 (covers whole late second)
		nextMs := targetMs + 450               // (now+1).600 -> prevRandao 600
		n := bnbNode(t, chain, 1234, headMs, true, &yes)
		st := newStateServer(t)
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
		cfg := bnbConfig(st.URL)
		p := ethListed(t, n, cfg)
		before := len(n.calls())

		e := extraOf(t, ethTrack(t, n, cfg, p))
		assert.Equal(t, targetMs, e.ValidUntilMs)
		seenTarget, seenLate, seenNext := 0, 0, 0
		for _, q := range quotesAfter(n, before) {
			switch {
			case q.number == 1235 && q.at == now+1:
				assert.Equal(t, int64(150), q.randao, "target block prevRandao")
				seenTarget++
			case q.number == 1235 && q.at == now+2:
				assert.Equal(t, int64(999), q.randao, "late block prevRandao")
				seenLate++
			case q.number == 1236 && q.at == now+1:
				assert.Equal(t, int64(600), q.randao, "carried block prevRandao")
				seenNext++
			default:
				t.Fatalf("unexpected quote block=%d at=%d randao=%d", q.number, q.at, q.randao)
			}
		}
		assert.Positive(t, seenTarget)
		assert.Positive(t, seenLate)
		assert.Positive(t, seenNext)

		for dir := range 2 {
			require.NotEmpty(t, e.Ladders[dir], "direction %d", dir)
			for _, pt := range e.Ladders[dir] {
				on, err := chain.quoteAtMs(l, dir, pt[0].ToBig(), targetMs, 1235)
				require.NoError(t, err)
				late, err := chain.quoteAtMs(l, dir, pt[0].ToBig(), lateMs, 1235)
				require.NoError(t, err)
				carried, err := chain.quoteAtMs(l, dir, pt[0].ToBig(), nextMs, 1236)
				require.NoError(t, err)
				assert.Equal(t, minBig(minBig(on, late), carried), pt[1].ToBig(),
					"exact millisecond decay across target, late and carried samples")
			}
		}
	})

	t.Run("whole-second .000 target boundary sets prevRandao to 0", func(t *testing.T) {
		chain := bnbChain()
		headMs := now*1000 + 550 // targetMs = (now+1).000 -> prevRandao 0
		n := bnbNode(t, chain, 1234, headMs, true, &yes)
		st := newStateServer(t)
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		cfg := bnbConfig(st.URL)
		p := ethListed(t, n, cfg)
		before := len(n.calls())

		e := extraOf(t, ethTrack(t, n, cfg, p))
		require.NotEmpty(t, e.Ladders[0])
		assert.Equal(t, (now+1)*1000, e.ValidUntilMs)
		quotes := quotesAfter(n, before)
		require.NotEmpty(t, quotes)
		seenTarget, seenLate := 0, 0
		for _, q := range quotes {
			switch q.at {
			case now + 1:
				assert.Equal(t, int64(0), q.randao, "target block prevRandao explicitly set to 0 at .000 boundary")
				seenTarget++
			case now + 2:
				assert.Equal(t, int64(999), q.randao, "late block prevRandao covers whole late second")
				seenLate++
			default:
				t.Fatalf("unexpected quote at=%d randao=%d", q.at, q.randao)
			}
		}
		assert.Positive(t, seenTarget)
		assert.Positive(t, seenLate)
	})

	t.Run("header without milliTimestamp learns headMs from 0x70 at head", func(t *testing.T) {
		chain := bnbChain()
		headMs := now*1000 + 700
		n := bnbNode(t, chain, 1234, headMs, false, &yes)
		st := newStateServer(t)
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		cfg := bnbConfig(st.URL)
		e := extraOf(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)))
		require.NotEmpty(t, e.Ladders[0])
		assert.Equal(t, headMs+450, e.ValidUntilMs)
	})

	t.Run("consecutive heads prefetch with readFactsAhead under BEP-706", func(t *testing.T) {
		chain := bnbChain()
		headMs := now*1000 + 250
		n := bnbNode(t, chain, 1234, headMs, true, &yes)
		st := newStateServer(t)
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		cfg := bnbConfig(st.URL)
		clock := time.UnixMilli(int64(headMs))
		tr := ethTracker(t, n, cfg, clock)
		tr.now = func() time.Time { return clock }

		first, err := tr.GetNewPoolState(context.Background(), ethListed(t, n, cfg), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.NotEmpty(t, extraOf(t, first).Ladders[0])
		assert.Equal(t, headMs+450, extraOf(t, first).ValidUntilMs)

		// advance the chain one 450 ms block to 1235
		headMs2 := headMs + 450
		n.block, n.time, n.ms = 1235, headMs2/1000, headMs2
		chain.precompile = func(at, number uint64, randao int64) (bool, []byte) {
			if number == 1235 && randao < 0 && at == headMs2/1000 {
				return true, packOut(baseTimeABI, "timestampMs", new(big.Int).SetUint64(headMs2))
			}
			sub := uint64(0)
			if randao >= 0 {
				sub = uint64(randao)
			}
			return true, packOut(baseTimeABI, "timestampMs", new(big.Int).SetUint64(at*1000+sub))
		}
		st.set(1236, 1236, map[common.Address]*big.Int{testCellA: deskSlot0(1236, false)})
		clock = clock.Add(450 * time.Millisecond)

		before := n.requestCounts()["eth_call"]
		second, err := tr.GetNewPoolState(context.Background(), first, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		e2 := extraOf(t, second)
		require.NotEmpty(t, e2.Ladders[0])
		assert.Equal(t, headMs2+450, e2.ValidUntilMs)
		assert.Equal(t, 3, n.requestCounts()["eth_call"]-before,
			"readFactsAhead + parallel askHead + late window sample")
	})

	t.Run("quote expiring mid-late-second is refused by .999 late sample", func(t *testing.T) {
		chain := bnbChain()
		l := chain.listings[1]
		headMs := now*1000 + 700
		targetMs := headMs + 450 // (now+1).150; late second is (now+2).000..(now+2).999
		l.printMs = now * 1000
		// expires at (now+2).500: alive at old late sample (now+2).150, expired before (now+2).999
		l.printMaxAgeMs = 2500
		n := bnbNode(t, chain, 1234, headMs, true, &yes)
		st := newStateServer(t)
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		cfg := bnbConfig(st.URL)
		p := ethListed(t, n, cfg)

		_, err := chain.quoteAtMs(l, 0, big.NewInt(1e18), targetMs+1000, 1235)
		require.NoError(t, err, "still alive at (T+1).150")
		_, err = chain.quoteAtMs(l, 0, big.NewInt(1e18), (now+2)*1000+999, 1235)
		require.Error(t, err, "expired by (T+1).999")
		unserved(t, ethTrack(t, n, cfg, p), "quote expiring at (T+1).500 refused")

		// boundary: expiring at (now+2).998 still refused; surviving through (now+2).999 quoted
		l.printMaxAgeMs = 2998
		n.reorg++
		unserved(t, ethTrack(t, n, cfg, p), "quote expiring at (T+1).998 refused")

		l.printMaxAgeMs = 2999
		n.reorg++
		require.NotEmpty(t, extraOf(t, ethTrack(t, n, cfg, p)).Ladders[0],
			"quote surviving through (T+1).999 quoted")
	})

	t.Run("header milliTimestamp from another second disagreeing with 0x70 refuses", func(t *testing.T) {
		for _, badHeaderMs := range []uint64{(now+1)*1000 + 200, (now-1)*1000 + 800} {
			chain := bnbChain()
			headMs := now*1000 + 700
			n := bnbNode(t, chain, 1234, headMs, false, &yes)
			n.ms = badHeaderMs
			st := newStateServer(t)
			st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
			cfg := bnbConfig(st.URL)
			unserved(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)),
				"fresh refresh refuses cross-second header milliTimestamp mismatch")
		}

		// also verify readFactsAhead on a consecutive head refuses cross-second header milliTimestamp mismatch
		chain := bnbChain()
		headMs := now*1000 + 250
		n := bnbNode(t, chain, 1234, headMs, true, &yes)
		st := newStateServer(t)
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		cfg := bnbConfig(st.URL)
		clock := time.UnixMilli(int64(headMs))
		tr := ethTracker(t, n, cfg, clock)
		tr.now = func() time.Time { return clock }

		first, err := tr.GetNewPoolState(context.Background(), ethListed(t, n, cfg), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.NotEmpty(t, extraOf(t, first).Ladders[0])

		headMs2 := headMs + 450 // now.700
		n.block, n.time, n.ms = 1235, headMs2/1000, (headMs2/1000+1)*1000+200
		chain.precompile = func(at, number uint64, randao int64) (bool, []byte) {
			if number == 1235 && randao < 0 && at == headMs2/1000 {
				return true, packOut(baseTimeABI, "timestampMs", new(big.Int).SetUint64(headMs2))
			}
			sub := uint64(0)
			if randao >= 0 {
				sub = uint64(randao)
			}
			return true, packOut(baseTimeABI, "timestampMs", new(big.Int).SetUint64(at*1000+sub))
		}
		st.set(1236, 1236, map[common.Address]*big.Int{testCellA: deskSlot0(1236, false)})
		clock = clock.Add(450 * time.Millisecond)

		second, err := tr.GetNewPoolState(context.Background(), first, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		unserved(t, second, "readFactsAhead refuses cross-second header milliTimestamp mismatch")
	})
}

// Where the listing and the word both carry, a fill may still read the word in the block after the target, one block
// (450 ms) later: that block is sampled too, at its own second. The state's own time stays its target block's.
func TestBNBSamplesTheCarriedBlockOneBlockLater(t *testing.T) {
	chain := bnbChain()
	chain.listings[1].view.Scopes = 2 | 8
	now := uint64(time.Now().Unix())
	headMs := now*1000 + 300
	targetMs := headMs + 450 // now.750
	nextMs := targetMs + 450 // now+1.200
	n := bnbNode(t, chain, 1234, headMs, true, nil)
	st := newStateServer(t)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
	cfg := bnbConfig(st.URL)
	p := ethListed(t, n, cfg)
	before := len(n.calls())
	e := extraOf(t, ethTrack(t, n, cfg, p))
	require.NotEmpty(t, e.Ladders[0])
	assert.Equal(t, targetMs, e.ValidUntilMs, "the target block's time")
	assert.Equal(t, bnbSecond(nextMs-100), e.ValidUntil)
	assert.Equal(t, now, e.ValidUntil, "the end, now+1.100, is inside second now+1")
	var carried int
	for _, q := range quotesAfter(n, before) {
		if q.number == 1236 {
			carried++
			assert.Equal(t, nextMs/1000, q.at)
			assert.Contains(t, q.state, testCellA, "the same slots")
		}
	}
	assert.Positive(t, carried)

	// the carried block's sample not read: the target block's outputs stand, valid to its time alone
	n.refuseNumber = 1236
	e = extraOf(t, ethTrack(t, n, cfg, p))
	require.NotEmpty(t, e.Ladders[0])
	assert.Equal(t, targetMs, e.ValidUntilMs, "the target block alone")
	assert.Equal(t, bnbSecond(targetMs-100), e.ValidUntil)
}

// A listing whose tip cap is under BNB Chain's default floor, 0.1 gwei, is not quoted: its fills would revert at the
// tips BNB Chain's blocks take.
func TestBNBDefaultTipCapFloor(t *testing.T) {
	chain := bnbChain()
	now := uint64(time.Now().Unix())
	n := bnbNode(t, chain, 1234, now*1000+100, true, nil)
	st := newStateServer(t)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := bnbConfig(st.URL)
	p := ethListed(t, n, cfg)
	require.NotEmpty(t, extraOf(t, ethTrack(t, n, cfg, p)).Ladders[0], "a cap at the floor")
	chain.listings[1].view.TipCap = 0x7009 // 0.09 gwei
	e := extraOf(t, ethTrack(t, n, cfg, p))
	assert.Empty(t, e.Ladders[0], "under the floor")
	assert.True(t, e.Idle)
}

// On BNB Chain a second is two blocks and more: a state that is not idle, quoted or waiting on its next block's
// update, is asked for at once, and an idle one idleRefreshEvery on, as on Ethereum, where a state that is not idle is
// asked for a second on.
func TestBNBAsksForAStateThatIsNotIdleAtOnce(t *testing.T) {
	chain := bnbChain()
	now := uint64(time.Now().Unix())
	n := bnbNode(t, chain, 1234, now*1000+100, true, nil)
	st := newStateServer(t)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := bnbConfig(st.URL)
	p := ethListed(t, n, cfg)

	quoted, next := ethRead(t, n, cfg, p, now)
	require.NotEmpty(t, extraOf(t, quoted).Ladders[0])
	assert.Equal(t, int64(now), next, "a quoted state")

	st.set(1235, 1235, nil)
	waiting, next := ethRead(t, n, cfg, p, now)
	e := extraOf(t, waiting)
	require.Empty(t, e.Ladders[0], "no update for the head's next block")
	require.False(t, e.Idle)
	assert.Equal(t, int64(now), next, "a state waiting on its update")

	eth := ethTracker(t, n, ethConfig(st.URL), time.Unix(int64(now), 0))
	assert.Equal(t, int64(now+1), eth.NextUpdateAt(waiting), "Ethereum: a second on")

	cfg.ApprovedDesks = nil
	idle, next := ethRead(t, n, cfg, p, now)
	require.True(t, extraOf(t, idle).Idle)
	assert.Equal(t, int64(now)+int64(idleRefreshEvery/time.Second), next, "an idle state")
}

// pammAPI is 48club's subscription serving a frame for each of its blocks: the desk's quote word for it.
type pammAPI struct{ blocks []uint64 }

func (a pammAPI) SubscribeNewQuotesV1(ctx context.Context, _ map[string]any) (*rpc.Subscription, error) {
	notifier, _ := rpc.NotifierFromContext(ctx)
	sub := notifier.CreateSubscription()
	go func() {
		for _, block := range a.blocks {
			_ = notifier.Notify(sub.ID, map[string]any{"blockNumber": block, "venues": []map[string]any{{"router": "0x01",
				"overrides": map[string]any{testCellA.Hex(): map[common.Hash]common.Hash{
					quoteKey(0): common.BigToHash(deskSlot0(block, false))}}}}})
		}
	}()
	return sub, nil
}

// BNB Chain's builder pushes its quotes and serves no one-shot read, so a front is quoted from the stream's frame for
// the head's next block, with nothing declared about how routes are submitted. A node that shows its head late finds
// that frame too, though the stream is two blocks on.
func TestBNBQuotesFromThe48clubStream(t *testing.T) {
	for name, blocks := range map[string][]uint64{"the head's next": {1235}, "two blocks on": {1235, 1236, 1237}} {
		t.Run(name, func(t *testing.T) { quotesFromTheStream(t, blocks) })
	}
}

func quotesFromTheStream(t *testing.T, blocks []uint64) {
	chain := bnbChain()
	now := uint64(time.Now().Unix())
	n := bnbNode(t, chain, 1234, now*1000+100, true, nil)
	srv := rpc.NewServer()
	require.NoError(t, srv.RegisterName("pamm", pammAPI{blocks}))
	ws, keys := srv.WebsocketHandler([]string{"*"}), make(chan string, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys <- r.Header.Get("x-48-api-key")
		ws.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	cfg := bnbConfig("ws" + strings.TrimPrefix(ts.URL, "http"))
	cfg.Fronts[0].StateMethod = methodStream
	cfg.Club48.APIKey = "k"
	require.NoError(t, cfg.validate())
	p := ethListed(t, n, cfg)
	tr := ethTracker(t, n, cfg, time.Now())
	last := func() bool {
		st := tr.streams[cfg.Fronts[0].Address][0].State(time.Minute)
		return st.BlockNumber != nil && st.BlockNumber.Uint64() == blocks[len(blocks)-1]
	}
	require.Eventually(t, last, 5*time.Second, 10*time.Millisecond, "every frame arrived")
	got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.NotEmpty(t, extraOf(t, got).Ladders[0])
	assert.Equal(t, "k", <-keys)
}

// A frame that writes the listing's desk contract for a block past the head's next leaves the listing unquoted, and is
// logged against the stream's url as a /state answer is.
func TestBNBAStreamsLaterBlockIsNotQuotedAndIsLogged(t *testing.T) {
	now := uint64(time.Now().Unix())
	n := bnbNode(t, bnbChain(), 1234, now*1000+100, true, nil)
	srv := rpc.NewServer()
	require.NoError(t, srv.RegisterName("pamm", pammAPI{[]uint64{1236}}))
	ts := httptest.NewServer(srv.WebsocketHandler([]string{"*"}))
	t.Cleanup(ts.Close)
	url := "ws" + strings.TrimPrefix(ts.URL, "http")
	cfg := bnbConfig(url)
	cfg.Fronts[0].StateMethod = methodStream
	require.NoError(t, cfg.validate())
	p := ethListed(t, n, cfg)
	logged := make(chan string, 8)
	tr, err := newPoolTracker(cfg, n.client(), func(url string, _ error) { logged <- url })
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.Empty(t, extraOf(t, got).Ladders[0])
		return len(logged) > 0
	}, 5*time.Second, 50*time.Millisecond)
	assert.Equal(t, url+" (titan.urls[0])", <-logged)
}

// A tip cap of 0 is no cap on a builder build, so a BNB Chain listing with none is quoted, and while it waits for its
// next block's update it is not idle: it is asked for again at once (the rule that idles a cap of 0 is the storage
// build's, where such a listing fills nothing).
func TestBNBCapZeroIsNoCap(t *testing.T) {
	chain := bnbChain()
	chain.listings[1].view.TipCap = 0
	now := uint64(time.Now().Unix())
	n := bnbNode(t, chain, 1234, now*1000+100, true, nil)
	st := newStateServer(t)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := bnbConfig(st.URL)
	p := ethListed(t, n, cfg)
	e := extraOf(t, ethTrack(t, n, cfg, p))
	require.NotEmpty(t, e.Ladders[0], "a cap of 0 quoted")
	assert.Zero(t, e.TipCapWei)

	st.set(1235, 1235, nil)
	waiting, next := ethRead(t, n, cfg, p, now)
	e = extraOf(t, waiting)
	require.Empty(t, e.Ladders[0], "no update for the head's next block")
	assert.False(t, e.Idle, "waiting for its update, not idle")
	assert.Equal(t, int64(now), next)
}

// BNB Chain's /state fetch waits 100 ms for the other urls once one answer holds an account, where Ethereum's waits
// titan's 300 ms: a url answering 250 ms in is left out on BNB Chain and kept on Ethereum. The slow url is listed first, so
// the fast url's answer is not url 0's and does not close the window early.
func TestBNBStateFetchMergeWindow(t *testing.T) {
	fast, slow := newStateServer(t), newStateServer(t)
	fast.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	slow.set(1235, 1235, map[common.Address]*big.Int{testCellB: deskSlot0(1235, false)})
	slow.delay = 250 * time.Millisecond
	chain := bnbChain()
	n := bnbNode(t, chain, 1234, uint64(time.Now().UnixMilli()), true, nil)
	for _, c := range []struct {
		name string
		cfg  *Config
		held int
	}{{"BNB Chain: 100 ms", bnbConfig(fast.URL), 1}, {"Ethereum: 300 ms", ethConfig(fast.URL), 2}} {
		c.cfg.Fronts[0].Titan.URLs = []string{slow.URL, fast.URL}
		answers, _ := ethTracker(t, n, c.cfg, time.Now()).stateAnswers(context.Background(), &c.cfg.Fronts[0], 0)
		assert.Len(t, answers, c.held, c.name)
	}
}

// BNB Chain's /state fetch times out at 400 ms where the config sets none, Ethereum's at 1 s: a url answering 600 ms
// in is not waited for on BNB Chain.
func TestBNBStateFetchTimeout(t *testing.T) {
	slow := newStateServer(t)
	slow.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	slow.delay = 600 * time.Millisecond
	chain := bnbChain()
	n := bnbNode(t, chain, 1234, uint64(time.Now().UnixMilli()), true, nil)
	eth := ethConfig(slow.URL)
	eth.Fronts[0].Titan.Timeout = 0
	for _, c := range []struct {
		name string
		cfg  *Config
		held int
	}{{"BNB Chain: 400 ms", bnbConfig(slow.URL), 0}, {"Ethereum: 1 s", eth, 1}} {
		answers, _ := ethTracker(t, n, c.cfg, time.Now()).stateAnswers(context.Background(), &c.cfg.Fronts[0], 0)
		assert.Len(t, answers, c.held, c.name)
	}
}

// The second after the target block's is sampled for a block that comes late, and unlike the carried block it keeps
// nothing standing: where that second refuses every size, the state quotes nothing, though the target block and the
// carried one (both in the target's second) fill.
func TestBNBLateSecondRefusingEverySizeQuotesNothing(t *testing.T) {
	chain := bnbChain()
	l := chain.listings[1]
	l.view.Scopes = 2 | 8
	now := uint64(time.Now().Unix())
	headMs := now*1000 + 50 // the target block at now.500, the carried one at now.950
	n := bnbNode(t, chain, 1234, headMs, true, nil)
	st := newStateServer(t)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, true)})
	cfg := bnbConfig(st.URL)
	p := ethListed(t, n, cfg)
	e := extraOf(t, ethTrack(t, n, cfg, p))
	require.NotEmpty(t, e.Ladders[0])
	assert.Equal(t, headMs+450, e.ValidUntilMs, "the target block's time")

	l.gapFromMs, l.gapToMs = (now+1)*1000, (now+3)*1000
	unserved(t, ethTrack(t, n, cfg, p), "the late second refuses every size")
}

// A refresh whose late second the node refuses fails, asked ahead beside the head read or not, and the state held
// stands: the target block's outputs are not quoted as if the second after had agreed.
func TestBNBFailsARefreshWhoseLateSecondIsRefused(t *testing.T) {
	now := uint64(time.Now().Unix())
	n := bnbNode(t, bnbChain(), 1234, now*1000+700, true, nil) // the target block at now+1.150
	st := newStateServer(t)
	// the maker's k-th post of the listing's word for block 1235
	post := func(k int) {
		w := deskSlot0(1235, false)
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: w.SetBit(w, 100+k, 1)})
	}
	cfg := bnbConfig(st.URL)
	clock := time.Now()
	tr := ethTracker(t, n, cfg, clock)
	tr.now = func() time.Time { return clock }
	p := ethListed(t, n, cfg)
	for k, name := range []string{"nothing asked ahead", "asked ahead"} {
		post(2 * k)
		n.refuseOverridesAfter = now + 1
		clock = clock.Add(time.Second)
		got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		assert.ErrorContains(t, err, "header not found", name)
		assert.Equal(t, p, got, name)

		n.refuseOverridesAfter = 0
		post(2*k + 1)
		clock = clock.Add(time.Second)
		p, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err, name)
		require.NotEmpty(t, extraOf(t, p).Ladders[0], name)
	}
}

// A word is quoted where it outlives the late second's sample, whose last millisecond is up to 1,999 ms after the target
// block. One of 4 s does, whatever the block's millisecond and however long before the block its desk stamped it here.
// One of 2 s, the next shorter life a desk's word can hold, does only where the block's millisecond makes up for that.
func TestBNBQuotesAWordThatOutlivesTheLateSecond(t *testing.T) {
	test.SkipCI(t)
	second := (uint64(time.Now().Unix()) + 5) * 1000
	for _, precompile := range []bool{false, true} {
		for _, life := range []uint64{2_000, 4_000} {
			for _, lead := range []uint64{0, 350, 1_100} {
				for _, m := range []uint64{0, 348, 349, 999} {
					name := fmt.Sprintf("precompile %t, a life of %d ms, stamped %d ms before, at millisecond %d", precompile, life, lead, m)
					chain, target := bnbChain(), second+m
					chain.listings[1].gapFromMs, chain.listings[1].gapToMs = target-lead+life+1, math.MaxUint64
					n := bnbNode(t, chain, 1234, target-450, true, &precompile)
					st := newStateServer(t)
					st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
					cfg := bnbConfig(st.URL)
					got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
					if life == 2_000 && m+1 < lead {
						unserved(t, got, name)
						continue
					}
					e := extraOf(t, got)
					assert.NotEmpty(t, e.Ladders[0], name)
					assert.NotEmpty(t, e.Ladders[1], name)
					assert.Equal(t, target, e.ValidUntilMs, name)
				}
			}
		}
	}
}

// The head's milliseconds are read only where they fall in the head's own second: a node that answers others has its
// head taken at the start of its second.
func TestBNBHeadMillisecondsOutsideItsSecondAreNotRead(t *testing.T) {
	chain := bnbChain()
	now := uint64(time.Now().Unix())
	n := bnbNode(t, chain, 1234, now*1000, false, nil)
	n.ms = (now+1)*1000 + 200
	st := newStateServer(t)
	st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := bnbConfig(st.URL)
	e := extraOf(t, ethTrack(t, n, cfg, ethListed(t, n, cfg)))
	require.NotEmpty(t, e.Ladders[0])
	assert.Equal(t, now*1000+450, e.ValidUntilMs)
}

// A route search works on a state some seconds old, by when BNB Chain is many blocks on: the state read at a head is
// quoted for the ten seconds after it, though its own block came 450 ms after the head, and no longer.
func TestBNBQuotesAStateSecondsOld(t *testing.T) {
	for _, c := range []struct {
		ageMs  uint64
		quoted bool
	}{{500, true}, {2_100, true}, {4_000, true}, {7_300, true}, {11_000, false}} {
		headMs := uint64(time.Now().UnixMilli()) - c.ageMs
		n := bnbNode(t, bnbChain(), 1234, headMs, true, nil)
		st := newStateServer(t)
		st.set(1235, 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		cfg := bnbConfig(st.URL)
		got, err := ethTracker(t, n, cfg, time.UnixMilli(int64(headMs+100))).GetNewPoolState(context.Background(),
			ethListed(t, n, cfg), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		ladder0 := extraOf(t, got).Ladders[0]
		require.NotEmpty(t, ladder0)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got, Opts: pool.FactoryOpts{StaleCheck: true}})
		if !c.quoted {
			assert.ErrorIs(t, err, ladder.ErrStale, "%d ms", c.ageMs)
			continue
		}
		require.NoError(t, err, "%d ms", c.ageMs)
		_, err = calc(sim, got.Tokens[0].Address, got.Tokens[1].Address, ladder0[0][0].ToBig(), nil)
		assert.NoError(t, err, "%d ms", c.ageMs)
	}
}

// A refresh's head read asks the door ahead, at the sizes the listing's last quoted refresh named, and on BNB Chain
// the late sample beside it, before the refresh knows whether a gate refuses the listing. Every gate is decided on the
// head read as on a refresh that asked nothing ahead: where one refuses the listing under its answer (its tip cap, BNB
// Chain's millisecond precompile, a desk no longer approved), the state is the one a tracker that holds nothing reads,
// with no ladder, though the answers asked ahead
// are there; and the next refresh asks nothing ahead, as a refresh of a refused listing asks the door nothing. Where
// none refuses it, the state taken from the answers asked ahead is that tracker's too, its end on BNB Chain the last
// whole second before the target block's time less the allowance configured (lastSecond).
func TestPrefetchedReadPassesNoGate(t *testing.T) {
	now := uint64(time.Now().Unix())
	headMs := now*1000 + 610
	targetMs := headMs + 450 // now+1.060: less 100 ms in second now, less 50 in second now+1
	for _, c := range []struct {
		name string
		bnb  bool
		gate func(cfg *Config, tr *PoolTracker, chain *fakeChain, n *node, precompile *bnbPrecompile)
		idle bool
		// the config's inclusionAllowanceMs (0: the chain's), and a quoted state's allowance and end in whole seconds
		// (allow 0: a gate refuses the listing)
		set, allow, until uint64
	}{
		{name: "BNB Chain, BEP-706 active, no gate", bnb: true, allow: 100, until: now - 1},
		{name: "BNB Chain, BEP-706 active, a 50 ms allowance", bnb: true, set: 50, allow: 50, until: now},
		{name: "BNB Chain, a tip cap under the floor", bnb: true, idle: true,
			gate: func(_ *Config, _ *PoolTracker, chain *fakeChain, _ *node, _ *bnbPrecompile) {
				chain.listings[1].view.TipCap = 0x7009 // 0.09 gwei
			}},
		{name: "BNB Chain, the precompile ignores prevRandao", bnb: true,
			gate: func(_ *Config, _ *PoolTracker, _ *fakeChain, _ *node, precompile *bnbPrecompile) {
				*precompile = precompileIgnoresRandao
			}},
		{name: "BNB Chain, the precompile disagrees at a new head", bnb: true,
			gate: func(_ *Config, _ *PoolTracker, _ *fakeChain, n *node, precompile *bnbPrecompile) {
				*precompile = precompileHeadMismatch
				n.reorg = 1
			}},
		{name: "Ethereum, a tip cap under the floor", idle: true,
			gate: func(_ *Config, _ *PoolTracker, chain *fakeChain, _ *node, _ *bnbPrecompile) {
				chain.listings[1].view.TipCap = 0x8001 // 0.1 gwei
			}},
		{name: "Ethereum, the desk not approved", idle: true,
			gate: func(_ *Config, tr *PoolTracker, _ *fakeChain, _ *node, _ *bnbPrecompile) {
				tr.desks.static = map[common.Address]struct{}{}
			}},
	} {
		chain, precompile := ethChain(), precompileBEP706
		var n *node
		var cfg *Config
		st := newStateServer(t)
		slot := uint64(1235)
		if c.bnb {
			chain = bnbChain()
			n = bnbNodeMode(t, chain, 1234, headMs, true, &precompile)
			cfg = bnbConfig(st.URL)
		} else {
			n = builderNode(t, chain, 1234)
			slot = slotAfter(n.time)
			cfg = ethConfig(st.URL)
		}
		cfg.InclusionAllowanceMs = c.set
		// the maker's k-th post of the listing's word for block 1235
		post := func(k int) {
			w := deskSlot0(1235, false)
			w.SetBit(w, 100+k, 1)
			st.set(slot, 1235, map[common.Address]*big.Int{testCellA: w})
		}
		clock := time.Now()
		// a refresh a second after the one before, so the head is probed and the answers fetched again: the eth_call
		// requests and door quotes it asked
		refresh := func(tr *PoolTracker, p entity.Pool) (entity.Pool, int, int) {
			t.Helper()
			clock = clock.Add(time.Second)
			before, k := n.requestCounts()["eth_call"], len(n.calls())
			got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			require.NoError(t, err, c.name)
			return got, n.requestCounts()["eth_call"] - before, len(quotesAfter(n, k))
		}
		tr := ethTracker(t, n, cfg, clock)
		tr.now = func() time.Time { return clock }
		post(1)
		last, _, _ := refresh(tr, ethListed(t, n, cfg))
		require.NotEmpty(t, extraOf(t, last).Ladders[0], c.name)

		if c.gate != nil {
			c.gate(cfg, tr, chain, n, &precompile)
		}
		post(2)
		got, calls, asked := refresh(tr, last)
		assert.Positive(t, asked, "%s: the sizes asked ahead in the head read", c.name)
		fresh := ethTracker(t, n, cfg, clock)
		if c.gate != nil {
			c.gate(cfg, fresh, chain, n, &precompile)
		}
		want, _, _ := refresh(fresh, last)
		assert.Equal(t, want.Extra, got.Extra, "%s: the state a tracker that asked nothing ahead reads", c.name)
		assert.Equal(t, want.Reserves, got.Reserves, c.name)
		assert.Equal(t, want.BlockNumber, got.BlockNumber, c.name)
		assert.Equal(t, want.Timestamp, got.Timestamp, c.name)
		e := extraOf(t, got)
		if c.allow != 0 {
			require.NotEmpty(t, e.Ladders[0], c.name)
			assert.Equal(t, 2, calls, "%s: the head read with the pinned read in it, and the late sample", c.name)
			assert.Equal(t, c.allow, e.AllowanceMs, c.name)
			assert.Equal(t, targetMs, e.ValidUntilMs, c.name)
			assert.Equal(t, c.until, e.ValidUntil, "%s: the last whole second before the end", c.name)
			assert.Equal(t, bnbSecond(targetMs-c.allow), e.ValidUntil, c.name)
			continue
		}
		unserved(t, got, c.name)
		assert.Equal(t, c.idle, e.Idle, c.name)

		// refused under its answer: the next refresh asks nothing ahead, its head read alone
		post(3)
		got, calls, asked = refresh(tr, got)
		unserved(t, got, c.name)
		assert.Zero(t, asked, "%s: nothing asked ahead after a refusal", c.name)
		assert.Equal(t, 1, calls, "%s: the head read alone", c.name)
	}
}
