package efficientprop

import (
	mbits "math/bits"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/holiman/uint256"
)

// The front's ladder, ported to the unit (PropAMMWords.hTotal to hLeft, PropAMMFront's _levelQ and _ladder). A desk
// answers a 128-bit quote whose high half says, of each side, a hard total in board units of
// the token the side pays, the share its first tier takes at the side's quoted price, the rungs the rest is split into
// and the step between them, and its reference: the side's running paid amount as its maker had seen it, rounded up.
// The front fills a side from its place on that ladder, net of all it has paid past the reference's edge, a whole
// order or nothing, and the side's board counts what it PAYS, each fill's output rounded up to a board unit of the
// output token.
//
// The tracker reads it to check its decode of doorView against the chain's own "left" of each side (ladderLefts), to
// ask a side with nothing left nothing, and to put a size on every level's end (ladderEdges). It prices nothing: every
// output quoted is the door's own answer at a sampled size.

const (
	// highTiers is PropAMMWords.TIERS: the eight first tiers, a byte a code, each a numerator over 80 (1/16, 1/10,
	// 1/8, 1/5, 1/4, 2/5, 1/2 and the whole total)
	highTiers = 0x50282014100a0805
	// boardMask is the board's running amount, 40 bits (PropAMMWords.bFilled)
	boardMask = 1<<40 - 1
	// ladderPPM is the front's PPM
	ladderPPM = 1_000_000
	// ladderPriceBits: the front refuses an anchor at or above 2^200 (PRICE_BOUND)
	ladderPriceBits = 200
	// sightSlackMs is PropAMMWords.SIGHT_SLACK_MS (4,096 ms), added to MAX_LEAD_MS + AGE_SLACK_MS for the
	// exponent-cut hold grace (PropAMMLandingCore._left).
	sightSlackMs uint64 = 4_096
)

var (
	// the walk's output scales: 1e36 on a bid (ASK_SCALE's twin), 2^96 on an ask (ASK_SCALE); and ASK_NUMERATOR,
	// 1e36 x 2^96, an ask level's rate over its price
	bidScale     = new(uint256.Int).Exp(uint256.NewInt(10), uint256.NewInt(36))
	askScale     = new(uint256.Int).Lsh(uint256.NewInt(1), 96)
	askNumerator = new(uint256.Int).Lsh(bidScale, 96)
)

// highTotal is a side's total, board units, and its exponent: m x 4^x, m the 9-bit mantissa and x the 4-bit exponent
// of the side's 13 bits (the bid's at bit 0, the ask's at 13); zero where the side is off, m zero or under 64 with x
// above 0 (PropAMMWords.hTotal). At most 511 x 4^15, under 2^39.
func highTotal(h uint64, bid bool) (t uint64, x uint) {
	f := h
	if !bid {
		f >>= 13
	}
	m := f & 0x1ff
	x = uint((f >> 9) & 15)
	if m >= 64 || x == 0 {
		t = m << (2 * x)
	}
	return t, x
}

// highLadder is a side's ladder (PropAMMWords.hLadder): its first tier's numerator over 80, its rungs (1 to 16) and
// its step in ppm, (m + 1) x the listing's step base x 2^x, m the step field's low 3 bits and x its high 2. stepPpm is
// the step base as doorView answers it (10, 5, 2 or 1), the front's STEP_BASES at the listing's code.
func highLadder(h uint64, bid bool, stepPpm uint64) (num, rungs, step uint64) {
	f := h >> 38
	if bid {
		f = h >> 26
	}
	num = (highTiers >> ((f & 7) << 3)) & 0xff
	rungs = (f>>3)&15 + 1
	step = (((f >> 7) & 7) + 1) * stepPpm << ((f >> 10) & 3)
	return num, rungs, step
}

// highRef is a side's reference, 7 bits (the bid's at bit 50, the ask's at 57).
func highRef(h uint64, bid bool) uint64 {
	if bid {
		return (h >> 50) & 0x7f
	}
	return (h >> 57) & 0x7f
}

// highPlace is a side's place on its quote, the one rule (PropAMMWords.hPlace): its total t and, for a board whose
// running amount is filled (40 bits), with U = 2^s the reference unit (s = 3 + 2x) and W = 128 U the window, the board
// amount past the reference's edge d = (filled - ref x U) mod W. A board within the window's top unit (d > W - U)
// stands behind the edge: its place is 0, and the fill that pays from it lifts the board to the edge. Any other
// board's place is d. lifted is the board a named fill starts from, modulo the 40-bit field. Every term is under
// 2^41.
func highPlace(h uint64, bid bool, filled uint64) (t, paid, lifted uint64) {
	var x uint
	t, x = highTotal(h, bid)
	s := 3 + 2*x
	m := uint64(0x80)<<s - 1
	d := (filled - highRef(h, bid)<<s) & m
	lift := (m + 1 - d) * ((d + uint64(1)<<s - 1) >> (s + 7))
	paid = (d + lift) & m
	lifted = (filled + lift) & boardMask
	return t, paid, lifted
}

// highLeft is what a side has left, board units: its total less its place, not below zero (PropAMMWords.hLeft), the
// rule the fill and doorView both read.
func highLeft(h uint64, bid bool, filled uint64) uint64 {
	t, paid, _ := highPlace(h, bid, filled)
	if t > paid {
		return t - paid
	}
	return 0
}

// highCut is PropAMMWords.hCut: whether side `bid` of the quote of high half `h` and maker time `ts` (ms) is held at
// zero on board `b` because the side's last named fill (tag at bits 4-51) lies less than `sightMs` before `ts` and was
// paid by a quote of a strictly larger exponent (payerExp at bits 247-250 > side exponent at bits 9-12 or 22-25).
func highCut(h uint64, bid bool, b *uint256.Int, ts, sightMs uint64) bool {
	tag := bits(b, 4, 48)
	end, carry := mbits.Add64(tag, sightMs, 0)
	if carry == 0 && ts >= end {
		return false
	}
	sideExp := (h >> 22) & 15
	if bid {
		sideExp = (h >> 9) & 15
	}
	return bits(b, 247, 4) > sideExp
}

// ladderBook is the fields of PropAMMFront.Book the walk reads: the side's total and its place on it (cursor), the
// bucket's room and the pool's or caller's cap on the output (outBound), all in base units of the token the side pays;
// the input bound (inBound); the fence (lim, price36); the side's quoted offset c (ppm); its first tier, rungs and
// step; and safe, the fillable view's hold of the input to the bound's worth at the quoted price.
type ladderBook struct {
	total, cursor, room, outBound, inBound, lim uint256.Int
	c, num, rungs, step                         uint64
	safe                                        bool
}

// levelQ is PropAMMFront._levelQ: a level's output per input unit, scaled (1e36 on a bid, 2^96 on an ask), its price
// at discount d ppm off the anchor a, the bid's rounded down and the ask's up, clamped to the fence lim; zero where it
// has no price. a is under 2^200, so a x 1e6 is under 2^220.
func levelQ(a *uint256.Int, d uint64, lim *uint256.Int, bid bool) (q uint256.Int) {
	if d >= ladderPPM {
		return q
	}
	var pu uint256.Int
	if bid {
		pu.Mul(a, uint256.NewInt(ladderPPM-d))
		pu.Div(&pu, uint256.NewInt(ladderPPM))
		if pu.Lt(lim) {
			return pu
		}
		return *lim
	}
	den := uint256.NewInt(ladderPPM - d)
	pu.Mul(a, uint256.NewInt(ladderPPM))
	pu.Add(&pu, den)
	pu.SubUint64(&pu, 1)
	pu.Div(&pu, den)
	if lim.Gt(&pu) {
		pu.Set(lim)
	}
	if !pu.IsZero() {
		q.Div(askNumerator, &pu)
	}
	return q
}

// levelEnds is the end of the first tier, floor(T x num / 80), and each rung's size, floor((T - tier) / rungs): level
// 0 ends at the tier, level j at the tier and j rungs, and the last at T (PropAMMFront._ladder).
func (k *ladderBook) levelEnds() (tier, rung uint256.Int) {
	tier.Mul(&k.total, uint256.NewInt(k.num))
	tier.Div(&tier, uint256.NewInt(80))
	rung.Sub(&k.total, &tier)
	rung.Div(&rung, uint256.NewInt(k.rungs))
	return tier, rung
}

// walk is PropAMMFront._ladder: the input the side takes, at most k.inBound, and the output it buys, scaled by D, which
// the caller floors (n / D); level j is priced at rate(c + j x step). From the side's place, bound by the least of
// what the ladder has left, the room and the output cap, each level takes the lesser of what it and the bound have
// left: where the remaining input is worth less at the level's rate it pays that worth and stops, else it pays the
// level's part for ceil(part x D / rate) of input and goes on. The fill refuses an order whose input x does not reach
// k.inBound (NotEnoughDepth): every fill is whole. A total is under 2^100 base units, the room under 2^96, the input
// under 2^128 and a rate under 2^200, so no product here leaves 256 bits.
func (k *ladderBook) walk(rate func(d uint64) uint256.Int, D *uint256.Int) (x, n uint256.Int) {
	pos := k.cursor
	if !pos.Lt(&k.total) {
		return x, n
	}
	var bound uint256.Int
	bound.Sub(&k.total, &pos)
	if k.room.Lt(&bound) {
		bound.Set(&k.room)
	}
	if k.outBound.Lt(&bound) {
		bound.Set(&k.outBound)
	}
	x.Set(&k.inBound)
	d := k.c
	if k.safe {
		q0 := rate(d)
		if q0.IsZero() {
			return uint256.Int{}, uint256.Int{}
		}
		var most uint256.Int
		most.Mul(&bound, D)
		most.Div(&most, &q0)
		if x.Gt(&most) {
			x.Set(&most)
		}
	}
	input := x
	end, rung := k.levelEnds()
	for j := uint64(0); ; j++ {
		if j == k.rungs {
			end.Set(&k.total)
		}
		if pos.Lt(&end) {
			var part, need, t uint256.Int
			part.Sub(&end, &pos)
			if part.Gt(&bound) {
				part.Set(&bound)
			}
			q := rate(d)
			if q.IsZero() {
				break
			}
			need.Mul(&part, D)
			need.Add(&need, &q)
			need.SubUint64(&need, 1)
			need.Div(&need, &q)
			if input.Lt(&need) {
				// the remaining input is worth less than the level's part: it pays that worth
				t.Mul(&input, &q)
				n.Add(&n, &t)
				input.Clear()
				break
			}
			t.Mul(&part, D)
			n.Add(&n, &t)
			input.Sub(&input, &need)
			bound.Sub(&bound, &part)
			pos.Add(&pos, &part)
			if input.IsZero() || bound.IsZero() {
				break
			}
		}
		if j == k.rungs {
			break
		}
		end.Add(&end, &rung)
		d += k.step
	}
	x.Sub(&x, &input)
	return x, n
}

// edges are the inputs at which the walk leaves each level it reaches from the side's place, ascending, at most 17: at
// each, the walk ends exactly on a level's end, and one unit of input more buys at the next level's price. No bound but
// the side's total is read (the bucket's room and the pool's caps are the door's to answer). Sizes, never prices.
func (k *ladderBook) edges(rate func(d uint64) uint256.Int, D *uint256.Int) []*uint256.Int {
	pos := k.cursor
	if !pos.Lt(&k.total) {
		return nil
	}
	end, rung := k.levelEnds()
	var cum uint256.Int
	var out []*uint256.Int
	d := k.c
	for j := uint64(0); ; j++ {
		if j == k.rungs {
			end.Set(&k.total)
		}
		if pos.Lt(&end) {
			var part, need uint256.Int
			part.Sub(&end, &pos)
			q := rate(d)
			if q.IsZero() {
				break
			}
			// part x D under 2^220, each need at most that: 17 of them stay under 2^225
			need.Mul(&part, D)
			need.Add(&need, &q)
			need.SubUint64(&need, 1)
			need.Div(&need, &q)
			cum.Add(&cum, &need)
			out = append(out, cum.Clone())
			pos.Set(&end)
		}
		if j == k.rungs {
			break
		}
		end.Add(&end, &rung)
		d += k.step
	}
	return out
}

// validStepPpm is whether a step base is one the front answers: 10, 5, 2 or 1 ppm.
func validStepPpm(s uint8) bool {
	return s == 10 || s == 5 || s == 2 || s == 1
}

// tenTo is 10^e, read-only.
func tenTo(e uint64) *uint256.Int {
	return big256.TenPow(e)
}

// ladderHigh is the quote's high half a view holds (depth[0], 64 bits), with its word 1 empty and a step base the
// front answers; false on any other view.
func ladderHigh(v DoorView) (uint64, bool) {
	if v.StepPpm == 0 || !validStepPpm(v.StepPpm) || v.PairWord == nil || v.Depth[0] == nil ||
		v.Depth[0].BitLen() > 64 || v.Depth[1] == nil || !v.Depth[1].IsZero() {
		return 0, false
	}
	return v.Depth[0].Uint64(), true
}

// ladderLefts is each direction's "left" as the chain answers it in doorView (the bid's depth[2],
// the ask's depth[3]: base units of the token the side pays), where the view's own words say the same: each side's
// highLeft of the quote's high half (depth[0]) over the board read beside it (r, the head read's extSloads: the bid's
// board word 8, the ask's 9, their running amount at bits 52-91) times the board unit of the token the side pays
// (PropAMMLandingCore._left: 10 to the pair word's board exponent of the other side), held at zero while highCut
// holds on that side (PropAMMWords.hCut, using the front's sight grace sightMs). When only one side's exponent was
// cut inside the grace, that side matches doorView's 0 and stays held while the healthy opposite side keeps quoting.
// ok is false where the view holds no high half (ladderHigh), r was not read, or any of it disagrees: the decode is
// then not the chain's, and the listing is not quoted.
func ladderLefts(v DoorView, r rungRead, sightMs uint64) (left [2]*uint256.Int, ok bool) {
	h, isLadder := ladderHigh(v)
	if !isLadder || !r.ok {
		return left, false
	}
	ts := bits(v.Word, 72, 48)
	for dir := range 2 {
		bid := sideIsBid(v.PairWord, dir)
		side, want := 1, v.Depth[3]
		if bid {
			side, want = 0, v.Depth[2]
		}
		exp, expOK := boardExp(v.PairWord, !bid)
		if !expOK || want == nil || r.board[side] == nil {
			return [2]*uint256.Int{}, false
		}
		var l *uint256.Int
		if highCut(h, bid, r.board[side], ts, sightMs) {
			l = new(uint256.Int)
		} else {
			l = uint256.NewInt(highLeft(h, bid, bits(r.board[side], 52, 40)))
			l.Mul(l, tenTo(uint64(exp))) // under 2^39 x 10^16
		}
		if !l.Eq(want) {
			return [2]*uint256.Int{}, false
		}
		left[dir] = l
	}
	return left, true
}

// ladderEdges are direction dir's sizes at each level's end from its side's place (ladderBook.edges): the side's quote from the view's high half and step base, its place from the board read
// beside it (r), the anchor the word's mantissa (bits 8-71) times 10 to the pair word's price-unit exponent (bits
// 96-103), the side's quoted offset the word's skew (the bid's bits 136-151, the ask's 152-167), and no fence. That is
// the fill's own walk on a listing that reads no price (WORD or NONE); on one that reads a print the fence may hold the
// first levels to its price, and a size then lies near its level's end, not on it. Sizes to ask the door at, never
// prices: none where the view holds no high half, the side has nothing left, or the anchor is one the front refuses.
func ladderEdges(v DoorView, dir int, r rungRead) []*uint256.Int {
	h, isLadder := ladderHigh(v)
	if !isLadder || !r.ok || v.Word == nil {
		return nil
	}
	bid := sideIsBid(v.PairWord, dir)
	side, skewAt := 1, uint(152)
	if bid {
		side, skewAt = 0, 136
	}
	exp, ok := boardExp(v.PairWord, !bid)
	if !ok || r.board[side] == nil {
		return nil
	}
	t, paid, _ := highPlace(h, bid, bits(r.board[side], 52, 40))
	if paid >= t {
		return nil
	}
	u := bits(v.PairWord, 96, 8)
	if u > 63 {
		return nil
	}
	var anchor uint256.Int
	_, overflow := anchor.MulOverflow(uint256.NewInt(bits(v.Word, 8, 64)), tenTo(u))
	if overflow || anchor.IsZero() || anchor.BitLen() > ladderPriceBits {
		return nil
	}
	a, unit := &anchor, tenTo(uint64(exp))
	var k ladderBook
	k.total.Mul(uint256.NewInt(t), unit)
	k.cursor.Mul(uint256.NewInt(paid), unit)
	k.num, k.rungs, k.step = highLadder(h, bid, uint64(v.StepPpm))
	k.c = bits(v.Word, skewAt, 16)
	var lim uint256.Int
	D := askScale
	if bid {
		lim.SetAllOne()
		D = bidScale
	}
	return k.edges(func(d uint64) uint256.Int { return levelQ(a, d, &lim, bid) }, D)
}
