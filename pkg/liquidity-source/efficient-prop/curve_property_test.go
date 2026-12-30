package efficientprop

import (
	"fmt"
	"math/big"
	"math/rand"
	"slices"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// contractLadderSpec holds the inputs to PropAMMFront._ladder (PropAMMFront.sol:1714-1757) and final floor (line 1504).
type contractLadderSpec struct {
	bid       bool
	inDec     uint8
	outDec    uint8
	baseExp   uint64
	quoteExp  uint64
	unitExp   uint64
	mantissa  uint64
	c         uint64
	high      uint64
	stepPpm   uint8
	filled    uint64
	lim       *big.Int // nil means unfenced (MaxUint256 on bid, 0 on ask)
	room      *big.Int // nil means unbounded
	outBound  *big.Int // nil means unbounded
	credit    bool
	creditCut int // optional custody/route boundary index for credit listings
}

func (s contractLadderSpec) scale() *uint256.Int {
	if s.bid {
		return bidScale
	}
	return askScale
}

func (s contractLadderSpec) anchor() *uint256.Int {
	a := new(big.Int).Mul(new(big.Int).SetUint64(s.mantissa), tenTo(s.unitExp))
	u, overflow := uint256.FromBig(a)
	if overflow {
		panic("anchor overflow")
	}
	return u
}

func (s contractLadderSpec) limU256() uint256.Int {
	var lim uint256.Int
	if s.lim != nil {
		lim.SetFromBig(s.lim)
		return lim
	}
	if s.bid {
		lim.SetAllOne()
	}
	return lim
}

func (s contractLadderSpec) book(inBound *big.Int) (ladderBook, func(uint64) uint256.Int) {
	t, paid, _ := highPlace(s.high, s.bid, s.filled)
	outExp := s.baseExp
	if s.bid {
		outExp = s.quoteExp
	}
	unit, _ := uint256.FromBig(tenTo(outExp))
	var k ladderBook
	k.total.Mul(uint256.NewInt(t), unit)
	k.cursor.Mul(uint256.NewInt(paid), unit)
	k.room.SetAllOne()
	if s.room != nil {
		k.room.SetFromBig(s.room)
	}
	k.outBound.SetAllOne()
	if s.outBound != nil {
		k.outBound.SetFromBig(s.outBound)
	}
	if inBound != nil {
		k.inBound.SetFromBig(inBound)
	}
	k.lim = s.limU256()
	k.c = s.c
	k.num, k.rungs, k.step = highLadder(s.high, s.bid, uint64(s.stepPpm))
	a := s.anchor()
	lim := k.lim
	rate := func(d uint64) uint256.Int { return levelQ(a, d, &lim, s.bid) }
	return k, rate
}

// eval mirrors PropAMMFront._ladder + final floor (n / D) bit-for-bit.
func (s contractLadderSpec) eval(in *big.Int) (used, out *big.Int) {
	k, rate := s.book(in)
	D := s.scale()
	x, n := k.walk(rate, D)
	n.Div(&n, D)
	return x.ToBig(), n.ToBig()
}

// activeEdges returns the exact cumulative input and rate of each active level of _ladder.
func (s contractLadderSpec) activeEdges() (edges []*big.Int, rates []*uint256.Int) {
	k, rate := s.book(nil)
	D := s.scale()
	pos := k.cursor
	if !pos.Lt(&k.total) {
		return nil, nil
	}
	var bound uint256.Int
	bound.Sub(&k.total, &pos)
	if k.room.Lt(&bound) {
		bound.Set(&k.room)
	}
	if k.outBound.Lt(&bound) {
		bound.Set(&k.outBound)
	}
	end, rung := k.levelEnds()
	var cum uint256.Int
	d := k.c
	for j := uint64(0); ; j++ {
		if j == k.rungs {
			end.Set(&k.total)
		}
		if pos.Lt(&end) {
			var part, need uint256.Int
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
			cum.Add(&cum, &need)
			qCopy := q
			edges = append(edges, cum.ToBig())
			rates = append(rates, &qCopy)
			bound.Sub(&bound, &part)
			pos.Add(&pos, &part)
			if bound.IsZero() {
				break
			}
		}
		if j == k.rungs {
			break
		}
		end.Add(&end, &rung)
		d += k.step
	}
	return edges, rates
}

// rateAt returns the active level's rate q at input x (using left-limit at the top edge).
func rateAt(edges []*big.Int, rates []*uint256.Int, x *big.Int) *uint256.Int {
	for i, e := range edges {
		if x.Cmp(e) < 0 {
			return rates[i]
		}
	}
	return rates[len(rates)-1]
}

// asked is what the tracker draws s's sizes from, the pool with no state, and s's direction.
func (s contractLadderSpec) asked(t *testing.T) (ask *askInputs, ep entity.Pool, dir int) {
	t.Helper()
	edges, rates := s.activeEdges()
	require.NotEmpty(t, edges)
	// the door's quoteFillable: what the side has left at its first level's price, under the last level's end
	_, paid := s.eval(edges[len(edges)-1])
	fillable := paid.Mul(paid, s.scale().ToBig())
	fillable.Quo(fillable, rates[0].ToBig())

	// PairWord: base is token 0 (bit 8) when bid is dir 0; for ask tests make ask dir 1 (base still token 0).
	pw := new(big.Int).SetBit(new(big.Int), 8, 1)
	pw.Or(pw, new(big.Int).Lsh(new(big.Int).SetUint64(s.unitExp), 96))
	pw.Or(pw, new(big.Int).Lsh(new(big.Int).SetUint64(s.baseExp), 112))
	pw.Or(pw, new(big.Int).Lsh(new(big.Int).SetUint64(s.quoteExp), 120))

	word := new(big.Int).Lsh(new(big.Int).SetUint64(s.mantissa), 8)
	if s.bid {
		word.Or(word, new(big.Int).Lsh(new(big.Int).SetUint64(s.c), 136))
	} else {
		word.Or(word, new(big.Int).Lsh(new(big.Int).SetUint64(s.c), 152))
	}

	outExp := s.baseExp
	if s.bid {
		outExp = s.quoteExp
	}
	left := new(big.Int).Mul(new(big.Int).SetUint64(highLeft(s.high, s.bid, s.filled)), tenTo(outExp))
	dir = 1
	if s.bid {
		dir = 0
	}
	view := DoorView{
		PairWord: pw,
		Word:     word,
		Depth:    [4]*big.Int{new(big.Int).SetUint64(s.high), new(big.Int), new(big.Int), new(big.Int)},
		StepPpm:  s.stepPpm,
	}
	var rr rungRead
	rr.ok = true
	rr.settings = new(big.Int)
	rr.board = [2]*big.Int{new(big.Int), new(big.Int)}
	if s.bid {
		view.Depth[2] = left
		rr.board[0] = new(big.Int).Lsh(new(big.Int).SetUint64(s.filled), 52)
	} else {
		view.Depth[3] = left
		rr.board[1] = new(big.Int).Lsh(new(big.Int).SetUint64(s.filled), 52)
	}
	if s.credit {
		view.CreditMode = 2
	}

	dec0, dec1 := s.inDec, s.outDec
	if !s.bid {
		dec0, dec1 = s.outDec, s.inDec
	}
	reserves := [2]*big.Int{new(big.Int), new(big.Int)}
	reserves[1-dir] = left
	ep = entity.Pool{
		Tokens: []*entity.PoolToken{
			{Address: "0x0000000000000000000000000000000000000001", Decimals: dec0},
			{Address: "0x0000000000000000000000000000000000000002", Decimals: dec1},
		},
		Reserves: entity.PoolReserves{reserves[0].String(), reserves[1].String()},
	}
	ask = &askInputs{
		view:     view,
		rungs:    rr,
		reserves: reserves,
		credit:   s.credit,
		layout:   true,
	}
	ask.tops[dir] = fillableOut{FillableAmountIn: fillable}
	ask.topsOK[dir] = true
	ask.lefts[dir] = left
	return ask, ep, dir
}

// buildCurve runs the real PoolTracker askInputs.sizes grid against s and constructs curve.
func (s contractLadderSpec) buildCurve(t *testing.T) (curve, []Point, []*big.Int, []*uint256.Int) {
	t.Helper()
	ask, ep, dir := s.asked(t)
	return s.curveOf(t, ask.tops[dir].FillableAmountIn, ask.sizes(&PoolTracker{}, ep)[dir])
}

// curveOf is the curve of a refresh that asks s at sizes.
func (s contractLadderSpec) curveOf(t *testing.T, fillable *big.Int, sizes []*big.Int) (curve, []Point, []*big.Int,
	[]*uint256.Int) {
	t.Helper()
	edges, rates := s.activeEdges()
	var pts []Point
	for _, sz := range sizes {
		u, o := s.eval(sz)
		if u.Cmp(sz) == 0 && o.Sign() > 0 && sz.BitLen() <= maxPointBits && o.BitLen() <= maxPointBits {
			xU, _ := uint256.FromBig(sz)
			yU, _ := uint256.FromBig(o)
			pts = append(pts, Point{xU, yU})
			if len(pts) == maxLadderPoints {
				break
			}
		}
	}
	require.NotEmpty(t, pts)
	require.LessOrEqual(t, pts[len(pts)-1][0].ToBig().Cmp(new(big.Int).Sub(fillable, new(big.Int).Rsh(fillable, 10))), 0,
		"no size in the depth's last 1/1024")
	from := len(pts)
	if s.credit && s.creditCut > 0 && s.creditCut < len(pts) {
		from = s.creditCut
	}
	cv, err := newStepCurve(pts, from, nil, nil)
	require.NoError(t, err)
	return cv, pts, edges, rates
}

// assertNeverOverquotesAndBoundedGap checks goQuote <= contractOutput and the proven upper bound on the gap:
//   - at any sampled point x[k]: gap == 0 (exact);
//   - inside span (x[k-1], x[k]):
//     gap <= ceil((x[k] - x[k-1]) * (q_lo - q_hi) / (4 * D)) + 33 * ceil(q_lo / D) + 2,
//     where q_lo is the active rate at x[k-1] and q_hi the active rate at x[k] (for same-rate spans q_lo == q_hi,
//     so the first term vanishes and gap <= 33 * ceil(q / D) + 2).
func assertNeverOverquotesAndBoundedGap(t *testing.T, label string, s contractLadderSpec, cv curve, pts []Point,
	edges []*big.Int, rates []*uint256.Int, inputs []*big.Int) (checked int) {
	t.Helper()
	D := s.scale().ToBig()
	fourD := new(big.Int).Mul(big.NewInt(4), D)
	for _, x := range inputs {
		if x.Sign() <= 0 {
			continue
		}
		xU, overflow := uint256.FromBig(x)
		if overflow {
			continue
		}
		var quoted uint256.Int
		if err := cv.quote(xU, &quoted); err != nil {
			continue
		}
		used, actual := s.eval(x)
		require.Zero(t, used.Cmp(x), "%s: quoted %s where contract only fills %s", label, x, used)
		goOut := quoted.ToBig()
		require.LessOrEqual(t, goOut.Cmp(actual), 0,
			"%s: OVERQUOTE at x=%s: goQuote=%s contract=%s diff=+%s",
			label, x, goOut, actual, new(big.Int).Sub(goOut, actual))
		gap := new(big.Int).Sub(actual, goOut)

		// Find containing span [x0, x1] to verify the proven analytical gap bound.
		k := 0
		for k < len(pts) && pts[k][0].ToBig().Cmp(x) < 0 {
			k++
		}
		if k < len(pts) && pts[k][0].ToBig().Cmp(x) == 0 {
			require.Zero(t, gap.Sign(), "%s: exact sampled point x=%s must have zero gap", label, x)
		} else {
			x0, x1 := pts[k-1][0].ToBig(), pts[k][0].ToBig()
			q0 := rateAt(edges, rates, x0).ToBig()
			q1 := rateAt(edges, rates, x1).ToBig()
			// ceil(q0 / D)
			unitRate := new(big.Int).Add(q0, new(big.Int).Sub(D, big.NewInt(1)))
			unitRate.Quo(unitRate, D)
			shiftBound := new(big.Int).Mul(big.NewInt(33), unitRate)
			shiftBound.Add(shiftBound, big.NewInt(2))
			// concavity chord sag: ceil((x1 - x0) * (q0 - q1) / (4 * D))
			sag := new(big.Int)
			if q0.Cmp(q1) > 0 {
				num := new(big.Int).Mul(new(big.Int).Sub(x1, x0), new(big.Int).Sub(q0, q1))
				num.Add(num, new(big.Int).Sub(fourD, big.NewInt(1)))
				sag.Quo(num, fourD)
			}
			bound := new(big.Int).Add(shiftBound, sag)
			require.LessOrEqual(t, gap.Cmp(bound), 0,
				"%s: gap at x=%s is %s, exceeds proven bound %s (shift=%s sag=%s)",
				label, x, gap, bound, shiftBound, sag)
		}
		checked++
	}
	// On a true PropAMMFront._ladder, steepens must never spuriously disable any chord.
	for k := 1; k < len(pts); k++ {
		require.True(t, cv.chord[k], "%s: span %d [%s..%s] chord spuriously disabled", label, k, pts[k-1][0], pts[k][0])
	}
	return checked
}

// Regression tests for the three concrete overquote cases (fenced plain PRINT, unfenced credit, fenced credit).
func TestCurveNeverOverquotesCeilRungBoundaries_ConcreteCases(t *testing.T) {
	scale36 := bidScale.ToBig()
	cases := []struct {
		name string
		spec contractLadderSpec
	}{
		{
			name: "PlainFencedPRINT_USDC_to_WETH_16rungs",
			spec: contractLadderSpec{
				bid: true, inDec: 6, outDec: 18, baseExp: 6, quoteExp: 16, unitExp: 36,
				mantissa: 400_000_000, c: 100,
				high:    qhHigh(qhSide{m: 100, x: 1, tier: 6, rungs: 16}, qhSide{m: 100, rungs: 1}),
				stepPpm: 10, lim: new(big.Int).Mul(big.NewInt(385_000_003), scale36),
			},
		},
		{
			name: "CreditUnfenced_USDC_to_WETH_4rungs",
			spec: contractLadderSpec{
				bid: true, inDec: 6, outDec: 18, baseExp: 6, quoteExp: 16, unitExp: 36,
				mantissa: 399_970_003, c: 100,
				high:    qhHigh(qhSide{m: 374, x: 0, tier: 6, rungs: 4}, qhSide{m: 100, rungs: 1}),
				stepPpm: 1, credit: true,
			},
		},
		{
			name: "CreditFenced_WBTC_to_WETH_4rungs",
			spec: contractLadderSpec{
				bid: true, inDec: 8, outDec: 18, baseExp: 8, quoteExp: 16, unitExp: 36,
				mantissa: 350_000_000_000, c: 100,
				high:    qhHigh(qhSide{m: 100, x: 2, tier: 6, rungs: 4, stepM: 4, stepX: 2}, qhSide{m: 100, rungs: 1}),
				stepPpm: 1, lim: new(big.Int).Mul(big.NewInt(349_800_000_003), scale36), credit: true,
			},
		},
	}

	rng := rand.New(rand.NewSource(1215))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cv, pts, edges, rates := tc.spec.buildCurve(t)
			var inputs []*big.Int
			for _, e := range edges {
				for _, d := range []int64{-1, 0, 1} {
					inputs = append(inputs, new(big.Int).Add(e, big.NewInt(d)))
				}
			}
			for _, p := range pts {
				for _, d := range []int64{-1, 0, 1} {
					inputs = append(inputs, new(big.Int).Add(p[0].ToBig(), big.NewInt(d)))
				}
			}
			top := edges[len(edges)-1]
			for range 200 {
				inputs = append(inputs, new(big.Int).Add(new(big.Int).Rand(rng, top), big.NewInt(1)))
			}
			checked := assertNeverOverquotesAndBoundedGap(t, tc.name, tc.spec, cv, pts, edges, rates, inputs)
			require.Greater(t, checked, 100)
		})
	}
}

// Property test across plain and credit listings, with and without a price band, bids and asks, walking every rung
// boundary (-1, 0, +1), every sampled point (-1, 0, +1), and fixed-seed random inputs.
func TestCurveNeverOverquotesContractLadder_Property(t *testing.T) {
	rng := rand.New(rand.NewSource(1215))
	stepBases := []uint8{1, 2, 5, 10}
	type pairShape struct {
		inDec, outDec     uint8
		baseExp, quoteExp uint64
		unitExp           uint64
		mantissaLo        int64
		mantissaHi        int64
	}
	// Realistic decimal pairings covering high output-per-input ratios (USDC->WETH, WBTC->WETH),
	// low output-per-input ratios (WETH->USDC), and equal-decimal pairs (wstETH->WETH).
	shapes := []pairShape{
		{inDec: 6, outDec: 18, baseExp: 6, quoteExp: 16, unitExp: 36, mantissaLo: 200_000_000, mantissaHi: 500_000_000},
		{inDec: 8, outDec: 18, baseExp: 8, quoteExp: 16, unitExp: 36, mantissaLo: 200_000_000_000, mantissaHi: 400_000_000_000},
		{inDec: 18, outDec: 6, baseExp: 12, quoteExp: 4, unitExp: 12, mantissaLo: 2_000_000_000_000, mantissaHi: 4_000_000_000_000},
		{inDec: 18, outDec: 18, baseExp: 12, quoteExp: 12, unitExp: 24, mantissaLo: 1_000_000_000_000, mantissaHi: 2_000_000_000_000},
	}

	totalChecked := 0
	for _, credit := range []bool{false, true} {
		for _, banded := range []bool{false, true} {
			for trial := range 40 {
				bid := trial%2 == 0
				sh := shapes[trial%len(shapes)]
				// For ask (quote in -> base out), swap decimals in the spec while keeping the same pair word.
				inDec, outDec := sh.inDec, sh.outDec
				if !bid {
					inDec, outDec = sh.outDec, sh.inDec
				}
				mant := uint64(sh.mantissaLo + rng.Int63n(sh.mantissaHi-sh.mantissaLo))
				if mant%2 == 0 {
					mant++ // bias toward non-divisible mantissas so ceil remainders occur often
				}
				m := uint64(64 + rng.Intn(448))
				x := uint64(rng.Intn(3))
				tier := uint64(rng.Intn(8))
				rungs := uint64(1 + rng.Intn(16))
				stepM := uint64(rng.Intn(8))
				stepX := uint64(rng.Intn(4))
				side := qhSide{m: m, x: x, tier: tier, rungs: rungs, stepM: stepM, stepX: stepX}
				var high uint64
				if bid {
					high = qhHigh(side, qhSide{m: 100, rungs: 1})
				} else {
					high = qhHigh(qhSide{m: 100, rungs: 1}, side)
				}
				stepPpm := stepBases[rng.Intn(len(stepBases))]
				c := uint64(rng.Intn(500))
				tot, _ := highTotal(high, bid)
				var filled uint64
				if trial%4 == 1 && tot > 10 {
					filled = uint64(rng.Int63n(int64(tot / 2)))
				}
				var lim *big.Int
				if banded {
					anchor := new(big.Int).Mul(new(big.Int).SetUint64(mant), tenTo(sh.unitExp))
					// Clamp either all levels or the first half of levels with a non-round ppm offset.
					clampPpm := int64(50 + rng.Intn(20_000))
					if bid {
						lim = new(big.Int).Mul(anchor, big.NewInt(ladderPPM-clampPpm))
						lim.Quo(lim, big.NewInt(ladderPPM))
						lim.Add(lim, big.NewInt(3))
					} else {
						lim = new(big.Int).Mul(anchor, big.NewInt(ladderPPM+clampPpm))
						lim.Quo(lim, big.NewInt(ladderPPM))
						lim.Add(lim, big.NewInt(3))
					}
				}
				spec := contractLadderSpec{
					bid: bid, inDec: inDec, outDec: outDec,
					baseExp: sh.baseExp, quoteExp: sh.quoteExp, unitExp: sh.unitExp,
					mantissa: mant, c: c, high: high, stepPpm: stepPpm, filled: filled,
					lim: lim, credit: credit, creditCut: 3 + rng.Intn(5),
				}
				cv, pts, edges, rates := spec.buildCurve(t)
				var inputs []*big.Int
				for _, e := range edges {
					for _, d := range []int64{-1, 0, 1} {
						inputs = append(inputs, new(big.Int).Add(e, big.NewInt(d)))
					}
				}
				for _, p := range pts {
					for _, d := range []int64{-1, 0, 1} {
						inputs = append(inputs, new(big.Int).Add(p[0].ToBig(), big.NewInt(d)))
					}
				}
				top := edges[len(edges)-1]
				for range 60 {
					inputs = append(inputs, new(big.Int).Add(new(big.Int).Rand(rng, top), big.NewInt(1)))
				}
				totalChecked += assertNeverOverquotesAndBoundedGap(t, "property", spec, cv, pts, edges, rates, inputs)
			}
		}
	}
	require.Greater(t, totalChecked, 10_000)
}

// Without a lender every price is a level's, whose ends the front's words say. Once a side has a ladder, its least size, its
// levels' ends and middles and its depth are asked, without the grid, and the state quotes the walk as closely, with a price
// band or none.
func TestASideWithoutALenderIsAskedAtItsLevels(t *testing.T) {
	rng := rand.New(rand.NewSource(1230))
	checked, most, grid := 0, 0.0, 0.0
	for trial := range 60 {
		side := qhSide{m: uint64(64 + rng.Intn(448)), x: uint64(rng.Intn(3)), tier: uint64(rng.Intn(8)),
			rungs: uint64(1 + rng.Intn(16)), stepM: uint64(rng.Intn(8)), stepX: uint64(rng.Intn(4))}
		spec := contractLadderSpec{bid: trial%2 == 0, inDec: 18, outDec: 6, baseExp: 12, quoteExp: 4, unitExp: 15,
			mantissa: uint64(2_000_000_000_001 + rng.Int63n(2_000_000_000_000)), c: uint64(rng.Intn(500)),
			stepPpm: []uint8{1, 2, 5, 10}[rng.Intn(4)], high: qhHigh(side, qhSide{m: 100, rungs: 1})}
		if !spec.bid {
			spec.inDec, spec.outDec, spec.high = 6, 18, qhHigh(qhSide{m: 100, rungs: 1}, side)
		}
		if trial%3 == 0 { // held to a price a little off the levels
			anchor := new(big.Int).Mul(new(big.Int).SetUint64(spec.mantissa), tenTo(spec.unitExp))
			ppm := int64(ladderPPM - 50 - rng.Intn(2_000))
			if !spec.bid {
				ppm = 2*ladderPPM - ppm
			}
			spec.lim = anchor.Mul(anchor, big.NewInt(ppm)).Quo(anchor, big.NewInt(ladderPPM))
		}
		swept, pts, edges, rates := spec.buildCurve(t)
		ask, ep, dir := spec.asked(t)
		var last Extra
		last.Ladders[dir] = pts
		b, err := json.Marshal(last)
		require.NoError(t, err)
		ep.Extra = string(b)
		ask.rungs.settings = new(big.Int).Lsh(big.NewInt(1_000|3<<18), 160)
		sizes := ask.sizes(&PoolTracker{}, ep)[dir]
		require.LessOrEqual(t, len(sizes), 2*len(edges)+3, "trial %d", trial)
		cv, pts, _, _ := spec.curveOf(t, ask.tops[dir].FillableAmountIn, sizes)
		var inputs []*big.Int
		for _, e := range edges {
			inputs = append(inputs, new(big.Int).Sub(e, big.NewInt(1)), e, new(big.Int).Add(e, big.NewInt(1)))
		}
		for range 300 {
			inputs = append(inputs, new(big.Int).Add(new(big.Int).Rand(rng, edges[len(edges)-1]), big.NewInt(1)))
		}
		checked += assertNeverOverquotesAndBoundedGap(t, fmt.Sprintf("trial %d", trial), spec, cv, pts, edges, rates, inputs)
		for _, x := range inputs {
			var got uint256.Int
			_, want := spec.eval(x)
			if cv.quote(uint256.MustFromBig(x), &got) != nil || swept.quote(uint256.MustFromBig(x), new(uint256.Int)) != nil {
				continue
			}
			most = max(most, 1-got.Float64()/uint256.MustFromBig(want).Float64())
			if swept.quote(uint256.MustFromBig(x), &got) == nil {
				grid = max(grid, 1-got.Float64()/uint256.MustFromBig(want).Float64())
			}
		}
	}
	require.Greater(t, checked, 5_000)
	t.Logf("at most %.3f parts in a million under the walk, %.3f with the grid", most*1e6, grid*1e6)
	assert.LessOrEqual(t, most, grid*1.1)
}

// The first span of a routed regime is quoted on its chord: a route takes its fee on the whole amount, so the step
// into it is flatter than any span behind it, and it judges none. Points as a credit listing of USDC in has them, its
// pool's own tokens paying up to 58,000, the side taking 180,000, at one price of 3,000.
func TestCurveQuotesTheFirstRoutedSpan(t *testing.T) {
	const from = 3
	for feePpm, first := range map[int64]int64{10: 58_227e6, 10_000: 58_500e6} {
		xs := []int64{14_443e6, 28_886e6, 57_773e6, first, 157_346e6, 179_000e6}
		door := func(x int64) *big.Int {
			y := new(big.Int).Mul(big.NewInt(x), tenTo(12))
			if x > 58_000e6 {
				y.Mul(y, big.NewInt(1e6-feePpm)).Quo(y, big.NewInt(1e6))
			}
			return y.Quo(y, big.NewInt(3_000))
		}
		pts := make([]Point, len(xs))
		for k, x := range xs {
			pts[k] = Point{uint256.NewInt(uint64(x)), uint256.MustFromBig(door(x))}
		}
		cv, err := newStepCurve(pts, from, nil, nil)
		require.NoError(t, err)
		var out uint256.Int
		for x := xs[from] + 1; x < xs[from+1]; x += 9_876_543_210 {
			require.NoError(t, cv.quote(uint256.NewInt(uint64(x)), &out))
			want := door(x)
			require.LessOrEqual(t, out.ToBig().Cmp(want), 0, "fee %d ppm: %d is quoted above the door", feePpm, x)
			short := new(big.Int).Sub(want, out.ToBig())
			require.LessOrEqual(t, short.Mul(short, big.NewInt(1e6)).Cmp(want), 0,
				"fee %d ppm: %d is quoted %s, over 1 ppm under the door's %s", feePpm, x, out.ToBig(), want)
		}
	}
}

// Any ladder of the front's, split in regimes with a fee on each routed one: every span but the steps is quoted on its
// chord, never above the door.
func TestCurveIsNeverFlatBehindAStep(t *testing.T) {
	rng := rand.New(rand.NewSource(28))
	routed := 0
	for trial := range 200 {
		bid := trial%2 == 0
		side := qhSide{m: uint64(64 + rng.Intn(448)), x: uint64(rng.Intn(3)), tier: uint64(rng.Intn(8)),
			rungs: uint64(1 + rng.Intn(16)), stepM: uint64(rng.Intn(8)), stepX: uint64(rng.Intn(4))}
		spec := contractLadderSpec{bid: bid, inDec: 6, outDec: 18, baseExp: 6, quoteExp: 16, unitExp: 36,
			mantissa: uint64(200_000_001 + 2*rng.Intn(150_000_000)), c: uint64(rng.Intn(500)), stepPpm: 10, credit: true,
			high: qhHigh(side, qhSide{m: 100, rungs: 1})}
		if !bid {
			spec.inDec, spec.outDec, spec.high = 18, 6, qhHigh(qhSide{m: 100, rungs: 1}, side)
		}
		_, pts, _, _ := spec.buildCurve(t)
		m := len(pts)
		if m < 6 {
			continue
		}
		// custody, a route paying back and a route borrowing, each route with a fee of its own on the whole amount
		from := 1 + rng.Intn(m-4)
		second := from + 2 + rng.Intn(m-from-2)
		fee := [2]int64{rng.Int63n(3_001), rng.Int63n(3_001)}
		slices.Sort(fee[:])
		door := func(x *big.Int, k int) *big.Int { // k the regime's first point or any of its
			_, y := spec.eval(x)
			switch {
			case k >= second:
				y.Mul(y, big.NewInt(1e6-fee[1])).Quo(y, big.NewInt(1e6))
			case k >= from:
				y.Mul(y, big.NewInt(1e6-fee[0])).Quo(y, big.NewInt(1e6))
			}
			return y
		}
		gas := make([]int64, m)
		ok := true
		for k := range pts {
			gas[k] = gasCustody
			if k >= from {
				gas[k] = gasRoute
			}
			if k >= second {
				gas[k] = gasVenus
			}
			pts[k][1] = uint256.MustFromBig(door(pts[k][0].ToBig(), k))
			ok = ok && (k == 0 || !pts[k][1].Lt(pts[k-1][1]))
		}
		if !ok {
			continue // a fee above the step's growth: the tracker keeps no such size
		}
		cv, err := newStepCurve(pts, from, gas, []int{second})
		require.NoError(t, err)
		for k := 1; k < m; k++ {
			if k == from || k == second {
				continue
			}
			require.True(t, cv.chord[k], "trial %d: span %d of %d is flat (routed from %d and %d, fees %v ppm)", trial, k, m,
				from, second, fee)
			x0, x1 := pts[k-1][0].ToBig(), pts[k][0].ToBig()
			for range 5 {
				x := new(big.Int).Rand(rng, new(big.Int).Sub(x1, x0))
				x.Add(x, x0)
				var out uint256.Int
				require.NoError(t, cv.quote(uint256.MustFromBig(x), &out))
				// one unit for the second floor, of the fee
				require.LessOrEqual(t, out.ToBig().Cmp(new(big.Int).Add(door(x, k), big.NewInt(1))), 0,
					"trial %d: %s is quoted above the door", trial, x)
			}
			if k > from {
				routed++
			}
		}
	}
	require.Greater(t, routed, 500)
}

// A credit listing's side of the most levels there are is asked at every level's end but the last's, on a first refresh
// and on a later one: between two sizes the walk is on one level, so no size is quoted under it by more than the floors
// and the chord's 16 units of input. With all that a later refresh asks, a side stays under the ladder's bound, its top
// among the sizes.
func TestACreditSideIsAskedAtEveryLevelsEnd(t *testing.T) {
	for _, bid := range []bool{true, false} {
		side := qhSide{m: 400, x: 2, tier: 2, rungs: 16, stepM: 4, stepX: 2}
		spec := contractLadderSpec{bid: bid, inDec: 6, outDec: 18, baseExp: 6, quoteExp: 16, unitExp: 36,
			mantissa: 250_000_001, c: 100, stepPpm: 10, credit: true, high: qhHigh(side, qhSide{m: 100, rungs: 1})}
		if !bid {
			spec.inDec, spec.outDec, spec.high = 18, 6, qhHigh(qhSide{m: 100, rungs: 1}, side)
		}
		cv, pts, edges, rates := spec.buildCurve(t)
		require.Len(t, edges, 17)
		prev := new(big.Int)
		for i, e := range edges[:16] {
			assert.True(t, slices.ContainsFunc(pts, func(p Point) bool { return p[0].ToBig().Cmp(e) == 0 }), "level %d's end", i)
			x := new(big.Int).Add(prev, e)
			x.Rsh(x, 1)
			prev = e
			if x.Cmp(pts[0][0].ToBig()) < 0 {
				continue
			}
			var got uint256.Int
			require.NoError(t, cv.quote(uint256.MustFromBig(x), &got))
			_, want := spec.eval(x)
			short := new(big.Int).Sub(want, got.ToBig())
			most := new(big.Int).Mul(big.NewInt(maxLadderRungs+1), rates[i].ToBig())
			most.Quo(most, spec.scale().ToBig()).Add(most, big.NewInt(2))
			assert.LessOrEqual(t, short.Cmp(most), 0, "level %d: %s under the walk's %s", i, short, want)
		}

		ask, ep, dir := spec.asked(t)
		from := len(pts) / 2
		last := Extra{CreditMode: 2, Credit: &Credit{}}
		last.Credit.Ladders[dir], last.Credit.From[dir] = pts, from
		last.Credit.StepGaps = &[2][]int{}
		last.Credit.StepGaps[dir] = []int{from + 2}
		b, err := json.Marshal(last)
		require.NoError(t, err)
		ep.Extra = string(b)
		ask.reserves[1-dir] = new(big.Int).Rsh(ask.reserves[1-dir], 1)
		ask.rungs.settings = new(big.Int).Lsh(big.NewInt(1_000|3<<18), 160)
		sizes := ask.sizes(&PoolTracker{}, ep)[dir]
		assert.LessOrEqual(t, len(sizes), maxLadderPoints)
		t.Logf("%d sizes", len(sizes))
		for i, e := range edges[:16] {
			assert.True(t, slices.ContainsFunc(sizes, func(s *big.Int) bool { return s.Cmp(e) == 0 }), "level %d's end", i)
		}
	}
}
