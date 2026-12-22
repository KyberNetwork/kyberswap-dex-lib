package efficientprop

import (
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// The front's vectors. Each test names its source: a test of the front's own rule
// (LadderRule.t.sol, held to the model LadderRef.sol), or a case
// worked by hand in the front's own operations (PropAMMWords.hTotal to hLeft, PropAMMFront._levelQ and _ladder,
// PropAMMLandingCore._left), the arithmetic in its comment.

// qhField is the board's field, 2^40 board units (LadderRef.FIELD).
const qhField = 1 << 40

// qhSide is one side of a quote's high half as LadderRef.Side states it: its total's mantissa and exponent, its first
// tier's code, its rungs (1 to 16), its step field and its reference.
type qhSide struct{ m, x, tier, rungs, stepM, stepX, ref uint64 }

// qhHigh is LadderRef.high: from bit 0, the bid's total (13 bits), the ask's, the bid's ladder (12), the ask's, the
// bid's reference (7), the ask's.
func qhHigh(bid, ask qhSide) uint64 {
	f := func(s qhSide) (uint64, uint64) {
		return s.m + s.x*512, s.tier + (s.rungs-1)*8 + (s.stepM+s.stepX*8)*128
	}
	tb, lb := f(bid)
	ta, la := f(ask)
	return tb + ta<<13 + lb<<26 + la<<38 + bid.ref<<50 + ask.ref<<57
}

// qhUnit is a side's reference unit at exponent x, 8 x 4^x board units (LadderRef.unit).
func qhUnit(x uint64) uint64 { return 8 << (2 * x) }

// qhRefUp is LadderRef.refOf, the kit's rule: the sight in whole units rounded up, modulo 128.
func qhRefUp(seen, x uint64) uint64 { return (seen + qhUnit(x) - 1) / qhUnit(x) % 128 }

// qhRefDown is LadderRef.refFloorOf: the sight in whole units rounded down, modulo 128.
func qhRefDown(seen, x uint64) uint64 { return seen / qhUnit(x) % 128 }

// qhEdge is LadderRef.edge: the TRUE board amount a reference names for a sight.
func qhEdge(t *testing.T, ref, x, seen uint64) uint64 {
	u := qhUnit(x)
	k := seen / u
	if k%128 == ref {
		return k * u
	}
	require.Equal(t, ref, (k+1)%128, "a reference not of this sight")
	return (k + 1) * u
}

// qhBoard is a side's TRUE paid amount, which never wraps (LadderRef); the front reads its 40-bit field.
type qhBoard struct{ paid uint64 }

func (b *qhBoard) field() uint64 { return b.paid & boardMask }

// named is a named fill of take board units on side bid of quote h as the front writes it (LadderRule._named): the
// board lifted to the reference's edge where it stood behind it, then the take. It returns the lift.
func (b *qhBoard) named(h uint64, bid bool, take uint64) uint64 {
	_, _, lifted := highPlace(h, bid, b.field())
	lift := (lifted - b.field()) & boardMask
	b.paid += lift + take
	return lift
}

// LadderRule.test_theTierTableAndTheStepGrid: the eight first tiers; the step's least (10) and widest (640) at the 10 ppm
// base, 50 and 100 exact; and at each step base (10, 5, 2, 1 ppm) the least step the base and the widest 64 bases.
func TestQuoteHighTierTableAndStepGrid(t *testing.T) {
	want := []uint64{5, 8, 10, 16, 20, 32, 40, 80}
	for code := range uint64(8) {
		s := qhSide{m: 100, rungs: 1, tier: code}
		num, rungs, _ := highLadder(qhHigh(s, s), true, 10)
		assert.Equal(t, want[code], num, "numerators over 80: 1/16, 1/10, 1/8, 1/5, 1/4, 2/5, 1/2, all")
		assert.Equal(t, uint64(1), rungs)
	}
	step := func(m, x, base uint64, bid bool) uint64 {
		s := qhSide{m: 100, rungs: 16, stepM: m, stepX: x}
		_, rungs, st := highLadder(qhHigh(s, s), bid, base)
		assert.Equal(t, uint64(16), rungs)
		return st
	}
	assert.Equal(t, uint64(10), step(0, 0, 10, false), "the least step")
	assert.Equal(t, uint64(640), step(7, 3, 10, false), "the widest step")
	assert.Equal(t, uint64(50), step(4, 0, 10, true), "50 ppm is exact")
	assert.Equal(t, uint64(100), step(4, 1, 10, true), "100 ppm is exact")
	for _, base := range []uint64{10, 5, 2, 1} {
		assert.Equal(t, base, step(0, 0, base, true), "the least step is the base")
		assert.Equal(t, 64*base, step(7, 3, base, false), "the widest is 64 bases")
	}
}

// LadderRule.test_aMantissaUnder64AboveExponent0PaysNothing_andSoDoesZero: a mantissa of 0, or under 64 with an
// exponent above 0, is the side off, with nothing left whatever its reference and the amount paid; every other code is
// on at m x 4^x. The floor itself: 63 x 4^1 is off, 64 x 4^1 is 256 board units, 1 x 4^0 is 1.
func TestQuoteHighSideOffUnderTheMantissaFloor(t *testing.T) {
	o := qhSide{m: 300, x: 3, tier: 2, rungs: 5}
	for x := range uint64(16) {
		for m := range uint64(512) {
			s := qhSide{m: m, x: x, tier: 3, rungs: 2}
			off := m == 0 || (m < 64 && x > 0)
			refs := []uint64{0, 1, 127, 64}
			fields := []uint64{0, boardMask, 8 << (2 * x), 1 << 39}
			n := 1
			if off {
				n = 4
			}
			for k := range n {
				s.ref = refs[k]
				for _, bid := range []bool{true, false} {
					h := qhHigh(s, o)
					if !bid {
						h = qhHigh(o, s)
					}
					tot, ex := highTotal(h, bid)
					require.Equal(t, x, uint64(ex))
					if off {
						require.Zero(t, tot, "an off code states no total: m %d, x %d", m, x)
						require.Zero(t, highLeft(h, bid, fields[k]), "and has nothing left")
					} else {
						require.Equal(t, m<<(2*x), tot, "an on code states m x 4^x")
					}
				}
			}
		}
	}
	at := func(m, x uint64) uint64 {
		tot, _ := highTotal(qhHigh(qhSide{m: m, x: x, rungs: 1}, o), true)
		return tot
	}
	assert.Zero(t, at(63, 1), "63 x 4: under the floor, off")
	assert.Equal(t, uint64(256), at(64, 1), "64 x 4: on")
	assert.Equal(t, uint64(1), at(1, 0), "1 x 4^0: on, exponent 0 takes any mantissa")
	assert.Equal(t, uint64(511)<<30, at(511, 15), "the largest total")
}

// LadderRule.test_theBoundOfTIsReached: at every exponent, 504 x 4^x seen at a unit's edge pays T - 1, then one board
// unit, then nothing; seen one board unit past an edge it offers the whole total at once and its first fill lifts the
// board U - 1 to the edge; a floor kit's quote seen one board unit before an edge offers T - (U - 1).
func TestQuoteHighBoundOfTIsReached(t *testing.T) {
	for x := range uint64(16) {
		u, tot := qhUnit(x), uint64(504)<<(2*x)
		b := qhBoard{paid: u * 1000}
		seen := b.paid
		s := qhSide{m: 504, x: x, tier: 1, rungs: 3, ref: qhRefUp(seen, x)}
		h := qhHigh(s, s)
		require.Equal(t, tot, highLeft(h, true, b.field()), "all of it at the start")
		b.named(h, true, tot-1)
		require.Equal(t, uint64(1), highLeft(h, true, b.field()), "T - 1 paid leaves one board unit")
		b.named(h, true, 1)
		require.Zero(t, highLeft(h, true, b.field()), "and then nothing")
		require.Equal(t, tot, b.paid-seen, "T was paid")

		b = qhBoard{paid: u*1000 + 1}
		seen = b.paid
		s.ref = qhRefUp(seen, x)
		h = qhHigh(s, s)
		require.Equal(t, tot, highLeft(h, true, b.field()), "one board unit past an edge: the whole total")
		require.Equal(t, u-1, b.named(h, true, tot), "the first fill lifts the board U - 1")
		require.Zero(t, highLeft(h, true, b.field()), "and the total sold, nothing")
		require.Equal(t, tot+u-1, b.paid-seen, "the board moved T and the lift")

		b = qhBoard{paid: u*1001 - 1}
		s.ref = qhRefDown(b.paid, x)
		require.Equal(t, tot-(u-1), highLeft(qhHigh(s, s), true, b.field()), "a floor kit's least offer")
	}
}

// LadderRule.test_aReferenceOneUnitHighOffersNothing: 511 x 4^4 (U = 2,048), seen 123,456,789, which has a remainder:
// one unit above the ceiling (60,282 mod 128 = 122, so 123) reads 259,349 board units paid, past the total: nothing;
// one above the floor is the ceiling itself, the whole total; at an edge (60,281 units) one unit high leaves nothing.
func TestQuoteHighReferenceOneUnitHighOffersNothing(t *testing.T) {
	s := qhSide{m: 511, x: 4, tier: 0, rungs: 16}
	seen := uint64(123_456_789)
	require.NotZero(t, seen%qhUnit(4), "the sight has a remainder")
	s.ref = (qhRefUp(seen, 4) + 1) % 128
	require.Equal(t, uint64(123), s.ref)
	_, paid, _ := highPlace(qhHigh(s, s), true, seen&boardMask)
	assert.Equal(t, uint64(259_349), paid, "127 units read as paid")
	assert.Zero(t, highLeft(qhHigh(s, s), true, seen&boardMask))
	s.ref = (qhRefDown(seen, 4) + 1) % 128
	assert.Equal(t, uint64(511)<<8, highLeft(qhHigh(s, s), true, seen&boardMask), "one above the floor is the ceiling")
	seen = 60_281 * qhUnit(4)
	s.ref = (qhRefUp(seen, 4) + 1) % 128
	assert.Zero(t, highLeft(qhHigh(s, s), true, seen&boardMask), "at an edge, one unit high: nothing")
}

// LadderRule.test_theAmountIsExactAcrossItsWrapAtEveryExponent: at every exponent, a quote signed under the 40-bit
// field's wrap (one board unit, just under a unit, a unit, half a total, a total) and filled across it reads the true
// paid amount since its maker's sight, to the board unit, at every take, and the side pays out exactly T from its edge.
func TestQuoteHighAmountIsExactAcrossTheWrap(t *testing.T) {
	for x := range uint64(16) {
		u, tot := qhUnit(x), uint64(511)<<(2*x)
		require.Zero(t, qhField%(128*u), "the field is a whole number of windows")
		for _, under := range []uint64{1, u - 1, u, tot / 2, tot} {
			b := qhBoard{paid: 3*qhField - under}
			seen := b.paid
			s := qhSide{m: 511, x: x, tier: 4, rungs: 7, ref: qhRefUp(seen, x)}
			h := qhHigh(s, s)
			edge := qhEdge(t, s.ref, x, seen)
			var lifts uint64
			for range 400 {
				tt, paid, _ := highPlace(h, false, b.field())
				require.Equal(t, tot, tt, "the total")
				since := uint64(0)
				if b.paid > edge {
					since = b.paid - edge
				}
				require.Equal(t, since, paid, "the place, across the wrap, to the board unit")
				left := highLeft(h, false, b.field())
				if left == 0 {
					break
				}
				lifts += b.named(h, false, min(tot/37+1, left))
			}
			assert.Equal(t, tot, b.paid-seen-lifts, "the side was paid out: exactly T")
			assert.Equal(t, edge+tot, b.paid, "the board ends at the edge and the total")
		}
	}
}

// LadderRule.test_oneBoardUnitPastTheGuardedLimitReopensByOneTotal: 504 x 4^x sold from a unit's edge as T, then
// (1,016 - 504) x 4^x of guarded fills: nothing; one board unit more and the side offers its whole total again.
func TestQuoteHighGuardedLimitReopensByOneTotal(t *testing.T) {
	for x := range uint64(16) {
		u, tot := qhUnit(x), uint64(504)<<(2*x)
		b := qhBoard{paid: 77 * 128 * u}
		seen := b.paid
		s := qhSide{m: 504, x: x, tier: 7, rungs: 1, ref: qhRefUp(seen, x)}
		h := qhHigh(s, s)
		b.named(h, true, tot-1)
		b.named(h, true, highLeft(h, true, b.field()))
		require.Equal(t, tot, b.paid-seen, "the named side paid T")
		require.Zero(t, highLeft(h, true, b.field()), "and has nothing left")
		b.paid += (1016 - 504) << (2 * x)
		require.Zero(t, highLeft(h, true, b.field()), "guarded fills of (1,016 - m) x 4^x: still nothing")
		b.paid++
		require.Equal(t, tot, highLeft(h, true, b.field()), "one board unit past the limit: the whole total again")
	}
}

// The hard total net of the seen reference, worked (PropAMMWords.hPlace): at exponent 0 (U = 8, W = 1,024) a maker who
// saw 12,345 board units states ceil(12,345 / 8) mod 128 = 1,544 mod 128 = 8, the edge 12,352. On the board it saw,
// d = (12,345 - 64) mod 1,024 = 1,017, past W - U = 1,016: behind the edge, place 0, the whole total, and the named fill
// lifts the board 7 to the edge. Twenty units of fills it had not seen later (12,365) d = 13: the side offers its total
// less 13. A floor kit's reference, 1,543 mod 128 = 7, offers its total less the sight's remainder, 1.
func TestQuoteHighPlaceIsNetOfTheSeenReference(t *testing.T) {
	s := qhSide{m: 300, tier: 5, rungs: 4, ref: qhRefUp(12_345, 0)}
	require.Equal(t, uint64(8), s.ref)
	h := qhHigh(s, s)
	tot, paid, lifted := highPlace(h, true, 12_345)
	assert.Equal(t, uint64(300), tot)
	assert.Zero(t, paid, "behind the edge")
	assert.Equal(t, uint64(12_352), lifted, "lifted 7 to the edge")
	_, paid, lifted = highPlace(h, true, 12_365)
	assert.Equal(t, uint64(13), paid, "the fills past the edge")
	assert.Equal(t, uint64(12_365), lifted, "no lift")
	assert.Equal(t, uint64(287), highLeft(h, true, 12_365))
	s.ref = qhRefDown(12_345, 0)
	require.Equal(t, uint64(7), s.ref)
	assert.Equal(t, uint64(299), highLeft(qhHigh(s, s), true, 12_345))
}

// LadderRule.test_theReadsSmallInstance_aSplitOf29And3Pays106AgainstTheWholes103AndTheExact106, in the walk's own
// operations: D = 3, q = 10 on both levels, level 0 ending at 97, place 0, an order of 32. The whole crosses level 0 for
// ceil(291 / 10) = 30 and pays floor(311 / 3) = 103; split 29 + 3, the first piece pays floor(290 / 3) = 96, the board
// adds ceil(96 / 97) = 1 unit of 97, and the second piece starts on level 0's edge and pays floor(30 / 3) = 10: 106.
// The board counts the output, rounded up to its unit, so a later piece starts past where the whole order's walk is.
func TestQuoteHighWalkSmallInstance(t *testing.T) {
	D := uint256.NewInt(3)
	rate := func(uint64) uint256.Int { return *uint256.NewInt(10) }
	// a total of 194, its first tier a half (97), one rung of 97
	k := ladderBook{num: 40, rungs: 1, step: 1}
	k.total.SetUint64(194)
	k.room.SetAllOne()
	k.outBound.SetAllOne()
	walk := func(cursor, in uint64) (uint64, uint64) {
		k.cursor.SetUint64(cursor)
		k.inBound.SetUint64(in)
		x, n := k.walk(rate, D)
		n.Div(&n, D)
		return x.Uint64(), n.Uint64()
	}
	x, whole := walk(0, 32)
	assert.Equal(t, uint64(32), x)
	assert.Equal(t, uint64(103), whole, "the whole order pays floor(311 / 3)")
	x, out1 := walk(0, 29)
	assert.Equal(t, uint64(29), x)
	assert.Equal(t, uint64(96), out1, "piece 1 pays floor(290 / 3)")
	place := (out1 + 97 - 1) / 97 * 97
	require.Equal(t, uint64(97), place, "the board adds one unit of 97: level 0's edge")
	x, out2 := walk(place, 3)
	assert.Equal(t, uint64(3), x)
	assert.Equal(t, uint64(10), out2, "piece 2 pays floor(30 / 3)")
	assert.Equal(t, uint64(106), out1+out2, "the split pays 106, more than the whole's 103")
}

// qhBidBook is a bid's book of a listing that reads no price: total output units, from cursor, inBound of input, with
// the ladder's first tier a fifth, four rungs and a step of 10 ppm; its rate at anchor a and its scale.
func qhBidBook(total, cursor, inBound uint64, a *uint256.Int) (ladderBook, func(uint64) uint256.Int) {
	k := ladderBook{num: 16, rungs: 4, step: 10}
	k.total.SetUint64(total)
	k.cursor.SetUint64(cursor)
	k.inBound.SetUint64(inBound)
	k.room.SetAllOne()
	k.outBound.SetAllOne()
	k.lim.SetAllOne()
	return k, func(d uint64) uint256.Int { return levelQ(a, d, &k.lim, true) }
}

// A full ladder walked to the unit (PropAMMFront._ladder and _levelQ, a bid that reads no price, so no fence): anchor
// 2e36 (two output units an input unit), offset 0, a total of 1,000 whose first tier is a fifth (200) and four rungs of
// 200, step 10 ppm. Level 0 takes ceil(200 / 2) = 100 of input; level j, at 2e36 x (1 - 10j / 1e6), takes
// ceil(200 / (2 - 2e-5 j)) = 101 for j = 1 to 4. So the side's whole 1,000 is 504 of input; 150 pays 200 and
// floor(50 x 1.99998) = 99, 299; an order of 505 takes 504 and is refused (NotEnoughDepth), as is any order on a
// sold-out side; the walk's level ends are 100, 201, 302, 403 and 504 of input.
func TestQuoteHighFullLadderWalk(t *testing.T) {
	a := uint256.MustFromBig(bi("2000000000000000000000000000000000000"))
	fill := func(cursor, in uint64) (uint64, uint64) {
		k, rate := qhBidBook(1_000, cursor, in, a)
		x, n := k.walk(rate, bidScale)
		n.Div(&n, bidScale)
		return x.Uint64(), n.Uint64()
	}
	x, out := fill(0, 504)
	assert.Equal(t, uint64(504), x, "the whole ladder, whole")
	assert.Equal(t, uint64(1_000), out)
	x, out = fill(0, 150)
	assert.Equal(t, uint64(150), x)
	assert.Equal(t, uint64(299), out, "level 0 whole, then 50 at 1.99998")
	x, _ = fill(0, 505)
	assert.Equal(t, uint64(504), x, "one unit over the side's whole: the walk takes 504 of 505, the fill refuses")
	x, out = fill(1_000, 1)
	assert.Zero(t, x, "a sold-out side takes nothing")
	assert.Zero(t, out)
	k, rate := qhBidBook(1_000, 0, 0, a)
	var got []uint64
	for _, e := range k.edges(rate, bidScale) {
		got = append(got, e.Uint64())
	}
	assert.Equal(t, []uint64{100, 201, 302, 403, 504}, got, "each level's end, as input")
}

// An order one unit over what is left, worked on the ladder above from a place of 600 (the side has paid its first tier
// and two rungs): rungs 3 and 4 are left, 101 of input each, 400 of output. 202 fills them whole; 203 is refused, the
// walk taking 202 of it.
func TestQuoteHighOrderOneUnitOverWhatIsLeft(t *testing.T) {
	a := uint256.MustFromBig(bi("2000000000000000000000000000000000000"))
	k, rate := qhBidBook(1_000, 600, 202, a)
	x, n := k.walk(rate, bidScale)
	n.Div(&n, bidScale)
	assert.Equal(t, uint64(202), x.Uint64())
	assert.Equal(t, uint64(400), n.Uint64(), "what is left, exactly")
	k.inBound.SetUint64(203)
	x, _ = k.walk(rate, bidScale)
	assert.Equal(t, uint64(202), x.Uint64(), "one unit over: the walk stops at 202, short of the order")
}

// Each step base (10, 5, 2, 1 ppm, the listing's, signed by no maker) moves an ask's levels by its own step: with a
// step field of 0 the step is the base itself, and rung j's rate is ASK_NUMERATOR / ceil(a x 1e6 / (1e6 - j x base))
// (PropAMMFront._unclamped and _levelQ), here at an anchor of 3e39: four bases, four different second levels.
func TestQuoteHighEachStepBasePricesItsRungs(t *testing.T) {
	a := uint256.MustFromBig(bi("3000000000000000000000000000000000000000"))
	var lim uint256.Int // an ask that reads no price: no floor
	seen := map[string]bool{}
	for _, base := range []uint64{10, 5, 2, 1} {
		s := qhSide{m: 100, rungs: 4}
		_, rungs, step := highLadder(qhHigh(s, s), false, base)
		require.Equal(t, uint64(4), rungs)
		require.Equal(t, base, step)
		for j := range uint64(4) {
			d := j * step
			den := big.NewInt(int64(ladderPPM - d))
			pu := new(big.Int).Mul(a.ToBig(), big.NewInt(ladderPPM))
			pu.Add(pu, den).Sub(pu, big.NewInt(1)).Quo(pu, den)
			want := new(big.Int).Quo(askNumerator.ToBig(), pu)
			q := levelQ(a, d, &lim, false)
			require.Equal(t, want.String(), q.ToBig().String(), "base %d, rung %d", base, j)
			if j == 1 {
				seen[want.String()] = true
			}
		}
	}
	assert.Len(t, seen, 4, "each base its own second level")
}

// The refusal by name (ErrGeneration): a front is read only where its desk code hash is one of the generation's, its
// builder desk's or its packed desk's; any other, the earlier generation's builder desk (b4f7512e) and packed desk
// (0972dba2) among them, is refused. And its doorView answer must be exactly 25 words (IPropAMMDoorFront.DoorView,
// the listing's step base last) naming a step base the front answers: an answer of 24 words, of 26, or one naming
// step base 3 is refused, never read as a listing never reserved. A 25-word answer reads whole.
func TestFrontOfAnotherGenerationIsRefusedByName(t *testing.T) {
	front := "0x00000000000000000000000000000000000f0f0f"
	builderHash := common.HexToHash("0x531dbe74be7f7326b30d9d2bf030853193a26aadf59185a30b26f4a3c17a9e07")
	storageHash := common.HexToHash("0xade6bed471ff001d34bbcfe90483318afba0d247129f26795e32f0c9817daef0")
	assert.NoError(t, generationOf(front, builderHash, true))
	assert.NoError(t, generationOf(front, storageHash, false))
	assert.ErrorIs(t, generationOf(front, builderHash, false), ErrGeneration, "builder hash rejected on storage chain")
	assert.ErrorIs(t, generationOf(front, storageHash, true), ErrGeneration, "storage hash rejected on builder chain")
	for _, h := range []string{"0xb4f7512e65eee793ac5939d62b8383d8544eb1ca850c276fd706e97a0b7938de",
		"0x0972dba2b21d750e0679e53404b218ee08e291b24b79194a666701306c1371f1",
		"0x1111111111111111111111111111111111111111111111111111111111111111", "0x00"} {
		assert.ErrorIs(t, generationOf(front, common.HexToHash(h), true), ErrGeneration, h)
		assert.ErrorIs(t, generationOf(front, common.HexToHash(h), false), ErrGeneration, h)
	}

	want := DoorView{
		PairWord: big.NewInt(0x100), Token0: common.HexToAddress("0x01"), Token1: common.HexToAddress("0x02"),
		Pool: common.HexToAddress("0x03"), BaseIndex: 1, QuoteIndex: 2, Flags: 1, KeyEpoch: 7, Desk: 3,
		WordIndex: 2, Scopes: 2, FenceBidPpm: 500, FenceAskPpm: 600, TipCap: 0x8001, ConfMul: 10, CreditMode: 1,
		BidFillMs: big.NewInt(11), AskFillMs: big.NewInt(12), Ticket: big.NewInt(13), Word: big.NewInt(14),
		Depth: [4]*big.Int{big.NewInt(21), big.NewInt(22), big.NewInt(23), big.NewInt(24)}, StepPpm: 5,
	}
	data, err := frontABI.Methods["doorView"].Outputs.Pack(want)
	require.NoError(t, err)
	require.Len(t, data, viewWords*32)
	var got doorViewOut
	require.NoError(t, unpackView(data, &got))
	assert.Equal(t, want, got.View, "25 words read whole")

	got = doorViewOut{}
	assert.ErrorIs(t, unpackView(data[:24*32], &got), ErrGeneration, "24 words")
	assert.ErrorIs(t, unpackView(append(append([]byte{}, data...), make([]byte, 32)...), &got), ErrGeneration,
		"26 words: go-ethereum alone would read the first 25 and drop the rest")
	assert.Equal(t, doorViewOut{}, got, "a refused answer leaves the view untouched")
	odd := want
	odd.StepPpm = 3
	data, err = frontABI.Methods["doorView"].Outputs.Pack(odd)
	require.NoError(t, err)
	assert.ErrorIs(t, unpackView(data, &got), ErrGeneration, "a step base the front never answers")
	assert.NoError(t, viewOf(zeroView()), "all zero: a listing never reserved")
}

// qhPairWord is a pair word whose base is token 0, with the price-unit exponent u and each side's board exponent (the
// bid's, the base's; the ask's, the quote's).
func qhPairWord(u, bidExp, askExp uint64) *big.Int {
	w := new(big.Int).SetUint64(1 << 8)
	w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(u), 96))
	w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(bidExp), 112))
	return w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(askExp), 120))
}

// qhBoards is the extSloads read of a listing's two boards with the running amounts bid and ask (bits 52-91).
func qhBoards(bid, ask uint64) rungRead {
	return rungRead{ok: true, controls: new(big.Int), settings: new(big.Int), board: [2]*big.Int{
		new(big.Int).Lsh(new(big.Int).SetUint64(bid), 52), new(big.Int).Lsh(new(big.Int).SetUint64(ask), 52)}}
}

// The chain's own "left" (PropAMMLandingCore._left: hLeft of the quote's high half over the side's board, times 10 to
// the pair word's board exponent of the token the side pays), worked: a bid of 300 x 4^0 with reference 8 and its
// board at 12,365, 13 units past the edge (TestQuoteHighPlaceIsNetOfTheSeenReference), has 287 units of 10^4 left,
// 2,870,000; a fresh ask of 100 x 4^1 = 400 units of 10^12, 4e14. A view whose "left" is a unit off, whose word 1 is
// not empty, or whose step base is none the front answers is not read.
func TestLeftsAreTheChainsOwn(t *testing.T) {
	h := qhHigh(qhSide{m: 300, tier: 5, rungs: 4, ref: 8}, qhSide{m: 100, x: 1, tier: 2, rungs: 3})
	v := DoorView{PairWord: qhPairWord(36, 12, 4), Word: big.NewInt(1), StepPpm: 10,
		Depth: [4]*big.Int{new(big.Int).SetUint64(h), new(big.Int), big.NewInt(2_870_000), bi("400000000000000")}}
	r := qhBoards(12_365, 0)
	left, ok := ladderLefts(v, r, sightSlackMs)
	require.True(t, ok)
	assert.Equal(t, "2870000", left[0].String(), "direction 0 sells the base: the bid")
	assert.Equal(t, "400000000000000", left[1].String())

	off := v
	off.Depth[2] = big.NewInt(2_870_001)
	_, ok = ladderLefts(off, r, sightSlackMs)
	assert.False(t, ok, "a unit off")
	off = v
	off.Depth[1] = big.NewInt(1)
	_, ok = ladderLefts(off, r, sightSlackMs)
	assert.False(t, ok, "word 1 not empty")
	off = v
	off.StepPpm = 3
	_, ok = ladderLefts(off, r, sightSlackMs)
	assert.False(t, ok, "a step base the front never answers")
	_, ok = ladderLefts(v, rungRead{}, sightSlackMs)
	assert.False(t, ok, "boards not read")
	off = v
	off.StepPpm = 0
	_, ok = ladderLefts(off, r, sightSlackMs)
	assert.False(t, ok, "no step base")
}

// The level ends as sizes (ladderEdges) on a bid that reads no price: the word's mantissa 2 at a
// price-unit exponent of 36, an anchor of 2e36; offset 0; a total of 250 x 4^2 = 4,000 units of 10^0 whose first tier
// is a fifth (800) and four rungs of 800, step 10 ppm. Level 0 takes 400 of input and each rung ceil(400 / (1 - 1e-5 j))
// = 401: the ends are 400, 801, 1,202, 1,603 and 2,004, and the walk at each pays exactly the levels before it, one
// unit more of input buying at the next level.
func TestEdgesLandOnEachLevelsEnd(t *testing.T) {
	h := qhHigh(qhSide{m: 250, x: 2, tier: 3, rungs: 4}, qhSide{m: 100, rungs: 1})
	v := DoorView{PairWord: qhPairWord(36, 12, 0), Word: big.NewInt(1 | 2<<8), StepPpm: 10,
		Depth: [4]*big.Int{new(big.Int).SetUint64(h), new(big.Int), big.NewInt(4_000), new(big.Int)}}
	edges := ladderEdges(v, 0, qhBoards(0, 0))
	var got []uint64
	for _, e := range edges {
		got = append(got, e.Uint64())
	}
	require.Equal(t, []uint64{400, 801, 1_202, 1_603, 2_004}, got)
	a := uint256.MustFromBig(bi("2000000000000000000000000000000000000"))
	k := ladderBook{num: 16, rungs: 4, step: 10}
	k.total.SetUint64(4_000)
	k.room.SetAllOne()
	k.outBound.SetAllOne()
	k.lim.SetAllOne()
	rate := func(d uint64) uint256.Int { return levelQ(a, d, &k.lim, true) }
	for j, e := range got {
		k.inBound.SetUint64(e)
		x, n := k.walk(rate, bidScale)
		n.Div(&n, bidScale)
		assert.Equal(t, e, x.Uint64())
		assert.Equal(t, uint64(800*(j+1)), n.Uint64(), "the walk at an edge pays the levels before it whole")
	}
	assert.Nil(t, ladderEdges(v, 0, qhBoards(4_000, 0)), "a side with nothing left has no edge")
	v.StepPpm = 0
	assert.Nil(t, ladderEdges(v, 0, qhBoards(0, 0)), "nor has a view with no step base")
}

// The state's validity (validUntil, PropAMMFront._evaluate): no depth word expires; a state lasts while its word
// stands (maker time plus life, less the age clock's lead) and its maker's consent stands (the controls' nonce plus 14
// days, the clock read at most 999 ms into a second). Worked: maker time 1.8e12 ms, an 8 s life: the word's last whole
// second is (1.8e12 + 8,000 - 999) / 1,000; a consent ending 5 s after the maker time ends first.
func TestValidityIsTheWordAndTheConsent(t *testing.T) {
	makerMs := uint64(1_800_000_000_000)
	word := new(big.Int).Lsh(new(big.Int).SetUint64(makerMs), 72)
	word.Or(word, new(big.Int).Lsh(big.NewInt(8), 120)).Or(word, big.NewInt(1)) // an 8 s life
	v := DoorView{PairWord: qhPairWord(36, 12, 4), Word: word, StepPpm: 10}
	controls := func(nonce uint64) *big.Int {
		c := new(big.Int).Lsh(new(big.Int).SetUint64(nonce), 16)
		return c.Or(c, big.NewInt(2)).Or(c, new(big.Int).Lsh(big.NewInt(1), 136))
	}
	wordEnd := (makerMs + 8_000 - 999) / 1_000
	assert.Equal(t, wordEnd, validUntil(v, 30_000, 0, controls(makerMs)), "consent far off: the word's end")
	consentEnd := makerMs + 5_000
	assert.Equal(t, (consentEnd-999)/1_000, validUntil(v, 30_000, 0, controls(consentEnd-consentMs)),
		"consent lapsing first: its last whole second")
	assert.Zero(t, validUntil(v, 30_000, 0, nil), "controls not read: no state")
	assert.Zero(t, validUntil(DoorView{Word: new(big.Int)}, 30_000, 0, controls(makerMs)), "no word: no state")
}

// The desk's firm state (PropAMMDesk.sol, slot 0x100 + i): the quote at bits 64-191, its version at 192-206, the firm
// state at 252. A firm quote of version 5 is firm; a plain quote of version 8,192 (its bit 205 set) is not. An answer
// whose firm quote writes no firm word counts only where the head's own quote word is firm and of the desk's epoch,
// unknown here: refused; the plain quote of version 8,192 needs no firm word.
func TestFirmBitIs252(t *testing.T) {
	const epoch, target = 7, 1_000
	quote := func(version uint64, firmState bool) common.Hash {
		w := new(big.Int).SetUint64(target)
		w.Or(w, new(big.Int).Lsh(big.NewInt(epoch), quoteEpochLo))
		w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(version), 192))
		if firmState {
			w.SetBit(w, quoteFirmBit, 1)
		}
		return common.BigToHash(w)
	}
	account := common.HexToAddress("0x00000000000000000000000000000000000000dd")
	l := listingSlots{account: account, stampAt: pairSlot(quoteWordBase, 3), firmAt: pairSlot(firmWordBase, 3),
		deskWord: common.BigToHash(new(big.Int).Lsh(big.NewInt(epoch), deskEpochLo)), deskKnown: true}
	covers := func(w common.Hash) bool {
		a := &answer{number: big.NewInt(target), accounts: map[common.Address]gethclient.OverrideAccount{
			account: {StateDiff: map[common.Hash]common.Hash{l.stampAt: w}}}}
		ok, _ := a.covers(l, false)
		return ok
	}
	firmV5, plainV8192 := quote(5, true), quote(8_192, false)
	require.Equal(t, 252, quoteFirmBit)
	assert.True(t, firm(firmV5))
	assert.False(t, firm(plainV8192), "the version's bit 13 is no firm state")
	assert.False(t, covers(firmV5), "a firm quote with no firm word: the head's must stand, and it is not read here")
	assert.True(t, covers(plainV8192))
}

// No level moves with age: the controls hold the listing's 32-bit key epoch at bits 136-167 (postControls refuses bits
// 168-207), and the window reads no age field there. Where the window's blocks cannot be placed (a clock no override
// places), each direction is blind: it is quoted no later than the block's own second.
func TestWindowReadsNoAge(t *testing.T) {
	s := pinned{time: 2_000_000_000, ms: 2_000_000_000_000,
		controls: new(big.Int).Or(big.NewInt(2), new(big.Int).Lsh(big.NewInt(1), 136))}
	c := frontClock{ClockMode: big.NewInt(1), AgeSlackMs: big.NewInt(0)}
	w := (&PoolTracker{}).window(s, c, [2]uint64{s.time + 5, s.time + 5}, printLife{})
	for dir := range 2 {
		require.True(t, w.blind[dir])
		assert.Equal(t, s.time, w.cap[dir], "not sampled past its block: quoted no later than the block's own second")
		assert.Equal(t, s.time+5, w.end[dir])
	}
}

// applied is the simulator after the fill of amountIn it quoted res for.
func applied(sim *PoolSimulator, in string, amountIn *big.Int, res *pool.CalcAmountOutResult) {
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: in, Amount: amountIn},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
}

// qhSim is a simulator of the test pool (WETH token 0, the base; USDC token 1) on state e, fresh.
func qhSim(t *testing.T, e Extra) (*PoolSimulator, error) {
	t.Helper()
	ts := time.Now().Unix()
	e.TipCapWei, e.ValidUntil = 1e8, uint64(ts)+20
	p := simPool(t, e.Ladders, ts)
	data, err := json.Marshal(e)
	require.NoError(t, err)
	p.Extra = string(data)
	return NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
}

// One fill a direction in a route, worked: the front moves a side's board by each fill's OUTPUT rounded up to a board
// unit of the output token (10^4 of USDC here), so a later fill of the same side can find less than the route's own
// amounts leave. The bid: 0.5 USDC a token (anchor 5e23), its whole tier a total of 65 x 4^2 = 1,040 units, 10,400,000
// USDC units, 2e12 wei each. A first fill of 9.980002e18 wei pays 4,990,001; the board rounds it up to 500 units,
// 5,000,000, so 5,400,000 is left, which 1.08e19 wei buys whole: an order of 1.0819e19 wei is refused (NotEnoughDepth),
// though from the first fill's own output it would fill whole. The simulator quotes no second fill.
func TestOneFillADirectionARoute(t *testing.T) {
	high := qhHigh(qhSide{m: 65, x: 2, tier: 7, rungs: 1}, qhSide{m: 100, tier: 7, rungs: 1})
	a := uint256.MustFromBig(bi("500000000000000000000000"))
	fill := func(cursor uint64, in *big.Int) (x, out *big.Int) {
		var k ladderBook
		k.total.SetUint64(10_400_000)
		k.cursor.SetUint64(cursor)
		k.room.SetAllOne()
		k.outBound.SetAllOne()
		k.lim.SetAllOne()
		k.inBound.SetFromBig(in)
		k.num, k.rungs, k.step = highLadder(high, true, 10)
		xs, n := k.walk(func(d uint64) uint256.Int { return levelQ(a, d, &k.lim, true) }, bidScale)
		n.Div(&n, bidScale)
		return xs.ToBig(), n.ToBig()
	}
	sizes := []*big.Int{bi("1000000000000000000"), bi("10000000000000000000"), bi("20800000000000000000")}
	var points []Point
	for _, size := range sizes {
		x, out := fill(0, size)
		require.Zero(t, x.Cmp(size), "each size filled whole")
		points = append(points, Point{uint256.MustFromBig(size), uint256.MustFromBig(out)})
	}
	require.Equal(t, "10400000", points[2][1].Dec(), "the top: the whole total")

	in1, in2 := bi("9980002000000000000"), bi("10819000000000000000")
	_, out1 := fill(0, in1)
	require.Equal(t, "4990001", out1.String())
	board := (uint64(4_990_001) + 9_999) / 10_000 * 10_000
	require.Equal(t, uint64(5_000_000), board, "the front's board: the output rounded up to 10^4")
	x, _ := fill(board, in2)
	assert.Equal(t, "10800000000000000000", x.String(), "the walk takes 1.08e19 of 1.0819e19: the front refuses")
	x, _ = fill(4_990_001, in2)
	assert.Equal(t, in2.String(), x.String(), "from the first fill's own output it would fill whole")

	gas := simGas
	sim, err := qhSim(t, Extra{Ladders: [2][]Point{points, nil}, Gas: &gas})
	require.NoError(t, err)
	res, err := calc(sim, simWETH, simUSDC, in1, nil)
	require.NoError(t, err)
	assert.Equal(t, "4990000", res.TokenAmountOut.Amount.String(), "the first fill, shifted chord (1 wei below exact 4990001)")
	applied(sim, simWETH, in1, res)
	_, err = calc(sim, simWETH, simUSDC, in2, nil)
	assert.ErrorIs(t, err, ErrSecondFill, "no second fill in a route")
}

// Class gas figures are keyed on chain and poolCodeVersion() (5 on the current pool build): no class figure is
// published yet until standalone whole-transaction executor measurements exist, so every chain (Ethereum, Base, BNB
// Chain, Arbitrum One, Robinhood Chain), every class, every build-kind mismatch, and every unknown or earlier
// poolCodeVersion() fails closed unless explicit ListingGas (or CreditListings for credit-mode listings) is set.
func TestOnlyMeasuredGasIsCharged(t *testing.T) {
	allChains := []valueobject.ChainID{
		0,
		valueobject.ChainIDEthereum,
		valueobject.ChainIDBase,
		valueobject.ChainIDBSC,
		valueobject.ChainIDArbitrumOne,
		valueobject.ChainIDRobinhood,
	}

	// Every chain and class at poolCodeVersion() == 5 — including Ethereum hook-pair — fails closed until measured,
	// as do unknown, unread (0), and earlier poolCodeVersion values.
	for _, cid := range allChains {
		for _, ver := range []uint32{0, 1, 2, 3, 4, poolCodeVersionCurrent, poolCodeVersionCurrent + 1, 99, math.MaxUint32} {
			for _, builder := range []bool{false, true} {
				for _, past := range []bool{false, true} {
					_, _, ok := gasOfClass(cid, ver, builder, past)
					assert.False(t, ok, "chain %d unmeasured or unknown poolCodeVersion=%d must fail closed: builder=%v past=%v",
						cid, ver, builder, past)
				}
			}
		}
	}

	// Simulator enforces the same fail-closed rules for all five chains (including Ethereum poolCodeVersion=5) and
	// unknown/earlier versions unless explicit ListingGas is provided.
	for _, tc := range []struct {
		name    string
		chainID valueobject.ChainID
		builder bool
	}{
		{"Ethereum", valueobject.ChainIDEthereum, true},
		{"BNB Chain", valueobject.ChainIDBSC, true},
		{"Base", valueobject.ChainIDBase, false},
		{"Arbitrum One", valueobject.ChainIDArbitrumOne, false},
		{"Robinhood Chain", valueobject.ChainIDRobinhood, false},
	} {
		_, err := qhSim(t, Extra{Ladders: simLadders(), Builder: tc.builder, PoolCodeVersion: poolCodeVersionCurrent, ChainID: tc.chainID})
		assert.ErrorIs(t, err, ErrInvalidState, "%s without ListingGas fails closed", tc.name)
		simExplicit, err := qhSim(t, Extra{Ladders: simLadders(), Builder: tc.builder, PoolCodeVersion: poolCodeVersionCurrent, ChainID: tc.chainID, Gas: &[2]int64{161_000, 152_000}})
		require.NoError(t, err, "%s with explicit ListingGas loads", tc.name)
		res, err := calc(simExplicit, simWETH, simUSDC, big.NewInt(1e18), nil)
		require.NoError(t, err)
		assert.Equal(t, int64(161_000), res.Gas, "%s explicit ListingGas, base in", tc.name)
	}
	for _, badVer := range []uint32{0, 3, 4, poolCodeVersionCurrent + 1, 99, math.MaxUint32} {
		_, err := qhSim(t, Extra{Ladders: simLadders(), Builder: true, PoolCodeVersion: badVer, ChainID: valueobject.ChainIDEthereum})
		assert.ErrorIs(t, err, ErrInvalidState, "poolCodeVersion=%d must fail closed", badVer)
	}

	// When a chain and poolCodeVersion has measured class figures, only that chain, build kind, and version quotes by
	// class; other chains, build-kind mismatches, and unknown versions still fail closed, and explicit ListingGas
	// overrides class gas.
	ethKey := classGasKey{chainID: valueobject.ChainIDEthereum, poolCodeVersion: poolCodeVersionCurrent}
	saved := classGasByChainVersion[ethKey]
	t.Cleanup(func() { classGasByChainVersion[ethKey] = saved })
	classGasByChainVersion[ethKey] = chainClassGas{
		hookBaseIn:  111_000,
		hookQuoteIn: 112_000,
	}
	bIn, qIn, ok := gasOfClass(valueobject.ChainIDEthereum, poolCodeVersionCurrent, true, false)
	assert.True(t, ok)
	assert.Equal(t, int64(111_000), bIn)
	assert.Equal(t, int64(112_000), qIn)

	_, _, mismatchOK := gasOfClass(valueobject.ChainIDEthereum, poolCodeVersionCurrent, false, false)
	assert.False(t, mismatchOK, "build-kind mismatch on Ethereum must fail closed")
	_, _, bscOK := gasOfClass(valueobject.ChainIDBSC, poolCodeVersionCurrent, true, false)
	assert.False(t, bscOK, "BNB Chain must not inherit Ethereum class gas")
	_, _, unknownOK := gasOfClass(valueobject.ChainIDEthereum, poolCodeVersionCurrent+1, true, false)
	assert.False(t, unknownOK, "unknown poolCodeVersion must fail closed even when current version is measured")
	_, _, zeroOK := gasOfClass(valueobject.ChainIDEthereum, 0, true, false)
	assert.False(t, zeroOK, "zero/unread poolCodeVersion must fail closed")

	simClass, err := qhSim(t, Extra{Ladders: simLadders(), Builder: true, PoolCodeVersion: poolCodeVersionCurrent, ChainID: valueobject.ChainIDEthereum})
	require.NoError(t, err)
	resClass, err := calc(simClass, simWETH, simUSDC, big.NewInt(1e18), nil)
	require.NoError(t, err)
	assert.Equal(t, int64(111_000), resClass.Gas)

	simOverride, err := qhSim(t, Extra{Ladders: simLadders(), Builder: true, PoolCodeVersion: poolCodeVersionCurrent, ChainID: valueobject.ChainIDEthereum, Gas: &[2]int64{161_000, 152_000}})
	require.NoError(t, err)
	resOverride, err := calc(simOverride, simWETH, simUSDC, big.NewInt(1e18), nil)
	require.NoError(t, err)
	assert.Equal(t, int64(161_000), resOverride.Gas, "explicit ListingGas overrides class gas")
}

// A side with nothing left is asked nothing (askInputs.sizes): the bid's 300 units sold past
// a fresh reference, while the ask, fresh, is sized as before.
func TestSoldOutSideIsAskedNothing(t *testing.T) {
	h := qhHigh(qhSide{m: 300, tier: 7, rungs: 1}, qhSide{m: 300, tier: 7, rungs: 1})
	v := DoorView{PairWord: qhPairWord(36, 12, 4), Word: big.NewInt(1 | 2<<8), StepPpm: 10,
		Depth: [4]*big.Int{new(big.Int).SetUint64(h), new(big.Int), new(big.Int), bi("300000000000000")}}
	r := qhBoards(300, 0)
	left, ok := ladderLefts(v, r, sightSlackMs)
	require.True(t, ok)
	require.Zero(t, left[0].Sign(), "the bid has nothing left")
	a := &askInputs{view: v, rungs: r, layout: true, lefts: left,
		reserves: [2]*big.Int{bi("100000000000000000000"), big.NewInt(1_000_000_000_000)}}
	points := a.sizes(&PoolTracker{}, simPool(t, [2][]Point{}, time.Now().Unix()))
	assert.Empty(t, points[0], "no size asked of a sold-out side")
	assert.NotEmpty(t, points[1], "the other side is sized")
}

// qhBoardWord builds a board storage word with tag (bits 4-51), filled (bits 52-91), and payerExp (bits 247-250).
func qhBoardWord(tag, filled, payerExp uint64) *big.Int {
	w := new(big.Int).Lsh(new(big.Int).SetUint64(tag), 4)
	w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(filled), 52))
	w.Or(w, new(big.Int).Lsh(new(big.Int).SetUint64(payerExp), 247))
	return w
}

// A one-side exponent cut inside the front's sight grace (PropAMMWords.hCut) zeroes only the cut side in doorView;
// the tracker must keep quoting the healthy opposite side, hold only the cut side, and resume both sides at the
// exact grace boundary (tag + MAX_LEAD_MS + AGE_SLACK_MS + SIGHT_SLACK_MS).
func TestOneSideExponentCutHoldKeepsHealthySideQuoting(t *testing.T) {
	const (
		leadMs     = 4_000
		ageSlackMs = 2_000
		sightMs    = leadMs + ageSlackMs + sightSlackMs // 10,096 ms (Ethereum, fill-rig cutHold)
	)
	// Direct check against fill-rig/cases/refusals.json cutHold: firstFill paid 0x04561caaeec20000 wei (312,469 board
	// units at exp 12) under payerExp 6; landing cuts bid exponent from 6 to 5 (high=0x009d452879a00bf4, ref=39) while
	// ask stays at exponent 6 (m=256, ref=0), inside holdMs=10,096.
	t.Run("fill-rig cutHold vector", func(t *testing.T) {
		const (
			bidFillMs = uint64(1_792_000_060_000)
			makerTime = uint64(1_792_000_070_095) // 1 ms inside 10,096 ms hold
			bidFilled = uint64(312_469)
			payerExp  = uint64(6)
			h         = uint64(0x009d452879a00bf4)
		)
		// Pair with 18/18 decimals (wstETH/WETH, boardExp=12 on both sides); ask untouched with exponent 6.
		askLeft := new(big.Int).Mul(new(big.Int).SetUint64(highLeft(h, false, 0)), tenTo(12))
		bidLeftBoundary := new(big.Int).Mul(new(big.Int).SetUint64(highLeft(h, true, bidFilled)), tenTo(12))
		require.Equal(t, "512000000000000000", bidLeftBoundary.String())
		require.Equal(t, "1048576000000000000", askLeft.String())

		r := rungRead{
			ok:       true,
			controls: new(big.Int),
			settings: new(big.Int),
			board:    [2]*big.Int{qhBoardWord(bidFillMs, bidFilled, payerExp), new(big.Int)},
		}
		v := DoorView{
			PairWord: qhPairWord(24, 12, 12),
			Word:     testWord(int64(makerTime), 30),
			StepPpm:  10,
			Depth:    [4]*big.Int{new(big.Int).SetUint64(h), new(big.Int), new(big.Int), askLeft},
		}
		left, ok := ladderLefts(v, r, sightMs)
		require.True(t, ok, "one-side exponent cut must not invalidate the listing")
		assert.Zero(t, left[0].Sign(), "cut bid stays held at 0")
		assert.Equal(t, askLeft, left[1], "healthy ask keeps its full left")

		// One millisecond later (ts == bidFillMs + sightMs): hold lifts and bidLeft resumes.
		v.Word = testWord(int64(bidFillMs+sightMs), 30)
		v.Depth[2] = bidLeftBoundary
		left, ok = ladderLefts(v, r, sightMs)
		require.True(t, ok)
		assert.Equal(t, bidLeftBoundary, left[0])
		assert.Equal(t, askLeft, left[1])
	})
	for _, tc := range []struct {
		name    string
		cutSide int // 0 = bid (dir 0), 1 = ask (dir 1)
	}{
		{name: "bid cut keeps ask quoting", cutSide: 0},
		{name: "ask cut keeps bid quoting", cutSide: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chain := trackedChain()
			chain.maxLeadMs = leadMs
			chain.ageSlackMs = ageSlackMs
			l := chain.listings[1]
			bidS := qhSide{m: 200, x: 5, tier: 7, rungs: 1}
			askS := qhSide{m: 200, x: 5, tier: 7, rungs: 1}
			if tc.cutSide == 0 {
				bidS.x = 4
			} else {
				askS.x = 4
			}
			l.high = qhHigh(bidS, askS)

			makerMs := uint64(time.Now().UnixMilli())
			tag := makerMs - (sightMs - 1) // 1 ms inside grace: ts < tag + sightMs
			l.view.Word = testWord(int64(makerMs), 30)
			l.boards[tc.cutSide] = qhBoardWord(tag, 0, 5)
			l.boards[1-tc.cutSide] = new(big.Int)

			n := chain.node(t, 1234)
			p := listed(t, n)

			// Inside grace: cut side held (empty), healthy opposite side still quoted.
			got := track(t, n, p)
			e := extraOf(t, got)
			assert.Empty(t, e.Ladders[tc.cutSide], "cut side must be held while ts < tag + sightMs")
			assert.NotEmpty(t, e.Ladders[1-tc.cutSide], "healthy opposite side must keep quoting")

			// Exact boundary (+1 ms): ts == tag + sightMs -> grace expired, both sides quote.
			l.view.Word = testWord(int64(tag+sightMs), 30)
			gotBoundary := track(t, n, p)
			eBoundary := extraOf(t, gotBoundary)
			assert.NotEmpty(t, eBoundary.Ladders[0], "bid resumes at exact sightMs boundary")
			assert.NotEmpty(t, eBoundary.Ladders[1], "ask resumes at exact sightMs boundary")
		})
	}
}
