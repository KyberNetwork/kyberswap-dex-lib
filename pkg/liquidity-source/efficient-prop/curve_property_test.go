package efficientprop

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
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
	a := new(big.Int).Mul(new(big.Int).SetUint64(s.mantissa), tenTo(s.unitExp).ToBig())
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
	unit, _ := uint256.FromBig(tenTo(outExp).ToBig())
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

// buildCurve runs the real PoolTracker askInputs.sizes grid against s and constructs curve.
func (s contractLadderSpec) buildCurve(t *testing.T) (curve, []Point, []*big.Int, []*uint256.Int) {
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
	left := new(big.Int).Mul(new(big.Int).SetUint64(highLeft(s.high, s.bid, s.filled)), tenTo(outExp).ToBig())
	dir := 1
	if s.bid {
		dir = 0
	}
	view := DoorView{
		PairWord: u256(pw),
		Word:     u256(word),
		Depth:    [4]*uint256.Int{u256(new(big.Int).SetUint64(s.high)), u256(new(big.Int)), u256(new(big.Int)), u256(new(big.Int))},
		StepPpm:  s.stepPpm,
	}
	var rr rungRead
	rr.ok = true
	rr.settings = u256(new(big.Int))
	rr.board = [2]*uint256.Int{u256(new(big.Int)), u256(new(big.Int))}
	if s.bid {
		view.Depth[2] = u256(left)
		rr.board[0] = u256(new(big.Int).Lsh(new(big.Int).SetUint64(s.filled), 52))
	} else {
		view.Depth[3] = u256(left)
		rr.board[1] = u256(new(big.Int).Lsh(new(big.Int).SetUint64(s.filled), 52))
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
	ep := entity.Pool{
		Tokens: []*entity.PoolToken{
			{Address: "0x0000000000000000000000000000000000000001", Decimals: dec0},
			{Address: "0x0000000000000000000000000000000000000002", Decimals: dec1},
		},
		Reserves: entity.PoolReserves{reserves[0].String(), reserves[1].String()},
	}
	ask := &askInputs{
		view:     view,
		rungs:    rr,
		reserves: [2]*uint256.Int(u256s(reserves[:])),
		credit:   s.credit,
		layout:   true,
	}
	ask.tops[dir] = fillableOut{FillableAmountIn: u256(fillable)}
	ask.topsOK[dir] = true
	ask.lefts[dir] = u256(left)

	sizes := ask.sizes(&PoolTracker{}, ep)[dir]
	var pts []Point
	for _, sz := range sizes {
		u, o := s.eval(sz.ToBig())
		if u.Cmp(sz.ToBig()) == 0 && o.Sign() > 0 && sz.BitLen() <= maxPointBits && o.BitLen() <= maxPointBits {
			xU, _ := uint256.FromBig(sz.ToBig())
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
	cv, err := newCurve(pts, from)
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
	// On a true PropAMMFront._ladder, steeper must never spuriously disable any chord.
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
					anchor := new(big.Int).Mul(new(big.Int).SetUint64(mant), tenTo(sh.unitExp).ToBig())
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
