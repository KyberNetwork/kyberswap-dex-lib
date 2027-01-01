package efficientprop

import (
	"math/big"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const bookPPM = 1_000_000

var (
	bookBidScale = new(big.Int).Exp(big.NewInt(10), big.NewInt(36), nil)                 // 1e36
	bookAskScale = new(big.Int).Lsh(big.NewInt(1), 96)                                   // ASK_SCALE
	bookAskNum   = new(big.Int).Mul(bookBidScale, bookAskScale)                          // ASK_NUMERATOR
	bookCap      = new(big.Int).Lsh(big.NewInt(1), 128)                                  // the front's bound on either leg
	bookNoMemory = uint64(1)<<48 - 1                                                     // a depth tag no test post carries
	bookExpires  = uint64(4_000_000_000)                                                 // a depth post's end, s
	bookHuge     = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 127), big.NewInt(1)) // more than any side holds
)

// fakeBook is one side of a fake door whose output is a floored concave walk of rungs, each at one price, from the
// side's fill memory: a stand-in for a door in the simulator's tests, packed in words the tests read back.
type fakeBook struct {
	bid              bool
	sizeExp, unitExp uint
	// each rung's cumulative size (16 bits, strictly rising) and offset (ppm, never falling, the first 0)
	sizes, offsets []uint64
	// price is the maker's level price, the output per input times 1e36; lim, where set, the fence's clip of it
	price, lim *big.Int
	// nonce is the depth post's; tag and filled the board word's depth tag and fill memory (board units), seq its
	// fill sequence
	nonce, tag, filled, seq uint64
	// minFill is the least the side fills, on its quote leg as the front counts it: the output of a bid, the input of
	// an ask; outBound, where set, the most it pays out (its pool's room, its desk's bucket), which a fill takes from
	minFill, outBound *big.Int
	// discount is the front's discount at the block, ppm, added to every rung's offset alike (PropAMMFront._discount)
	discount uint64
}

// memory is the fill memory the side fills from, board units: none under another post's tag.
func (b *fakeBook) memory() uint64 {
	if b.tag != b.nonce {
		return 0
	}
	return b.filled
}

func shl(v uint64, n uint) *big.Int { return new(big.Int).Lsh(new(big.Int).SetUint64(v), n) }

// amount24 is the front's 24-bit amount at or under v, an 18-bit mantissa times ten to a 6-bit exponent, and the
// amount it stands for (PropAMMLaneLib.amount24).
func amount24(v *big.Int) (field uint64, amount *big.Int) {
	m, e := new(big.Int).Set(v), uint64(0)
	for m.BitLen() > 18 {
		m.Quo(m, big.NewInt(10))
		e++
	}
	return m.Uint64() | e<<18, m.Mul(m, pow10(uint(e)))
}

func pow10(e uint) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(e)), nil) }

// depth is the side's two depth words (PropAMMWords: depth).
func (b *fakeBook) depth() (d0, d1 *big.Int) {
	d0, d1 = big.NewInt(1), new(big.Int)
	d0.Or(d0, shl(b.nonce, 12)).Or(d0, shl(bookExpires, 60)).Or(d0, shl(uint64(b.sizeExp), 112))
	for j := range b.sizes {
		rung := b.sizes[j] | b.offsets[j]<<16
		if j < 3 {
			d0.Or(d0, shl(rung, 120+36*uint(j)))
		} else {
			d1.Or(d1, shl(rung, 36*uint(j-3)))
		}
	}
	if len(b.sizes) > 3 {
		d0.SetBit(d0, 118, 1)
	}
	return d0, d1
}

// board is the side's board word (PropAMMWords.board): its depth tag, fill memory and fill sequence.
func (b *fakeBook) board() *big.Int {
	w := big.NewInt(1)
	return w.Or(w, shl(b.tag, 4)).Or(w, shl(b.filled, 52)).Or(w, shl(b.seq, 236))
}

// unit is the side's board unit, in base units of its input token.
func (b *fakeBook) unit() *big.Int { return pow10(b.unitExp) }

// level is a rung's price as the walk takes it, at offset d: the maker's price less the offset, clipped to the fence
// (PropAMMFront._unclamped and the walk's clamp), the output per input times 1e36 for a bid and times 2^96 for an ask.
func (b *fakeBook) level(d uint64) *big.Int {
	ppm := big.NewInt(bookPPM)
	if b.bid {
		pu := new(big.Int).Mul(b.price, big.NewInt(int64(bookPPM-d)))
		pu.Quo(pu, ppm)
		if b.lim != nil && b.lim.Cmp(pu) < 0 {
			pu.Set(b.lim)
		}
		return pu
	}
	den := big.NewInt(int64(bookPPM - d))
	px := new(big.Int).Mul(b.price, ppm)
	px.Add(px, den).Sub(px, big.NewInt(1)).Quo(px, den)
	if b.lim != nil && b.lim.Cmp(px) > 0 {
		px.Set(b.lim)
	}
	if px.Sign() == 0 {
		return new(big.Int)
	}
	return new(big.Int).Quo(bookAskNum, px)
}

// scale is what the walk divides its scaled output by, once.
func (b *fakeBook) scale() *big.Int {
	if b.bid {
		return bookBidScale
	}
	return bookAskScale
}

// walk is PropAMMFront._walk on the packed words: the input it fills, x, of amountIn and the scaled output, n.
func (b *fakeBook) walk(amountIn *big.Int) (x, n *big.Int) {
	x, n = new(big.Int), new(big.Int)
	if amountIn.Sign() <= 0 {
		return x, n
	}
	w0, w1 := b.depth()
	bd := b.board()
	unit := b.unit()
	scale := new(big.Int).Mul(pow10(uint(bits(w0, 112, 6))), unit)
	filled := uint64(0)
	if bits(bd, 4, 48) == bits(w0, 12, 48) {
		filled = bits(bd, 52, 40)
	}
	cursor := new(big.Int).Mul(new(big.Int).SetUint64(filled), unit)
	outBound := bookCap
	if b.outBound != nil && b.outBound.Cmp(bookCap) < 0 {
		outBound = b.outBound
	}
	limit := new(big.Int).Add(outBound, big.NewInt(1))
	limit.Mul(limit, b.scale()).Sub(limit, big.NewInt(1))
	prev := new(big.Int)
	for j := range uint(10) {
		if j == 3 && w0.Bit(118) == 0 {
			break
		}
		rg := bits(w0, 120+36*j, 36)
		if j >= 3 {
			rg = bits(w1, 36*(j-3), 36)
		}
		size := rg & 0xffff
		if size == 0 {
			break
		}
		h := new(big.Int).Mul(new(big.Int).SetUint64(size), scale)
		if h.Cmp(cursor) <= 0 {
			prev = h
			continue
		}
		d := rg>>16 + b.discount
		if d >= bookPPM {
			break
		}
		q := b.level(d)
		if q.Sign() == 0 {
			break
		}
		from := prev
		if cursor.Cmp(prev) > 0 {
			from = cursor
		}
		t := new(big.Int).Sub(h, from)
		if left := new(big.Int).Sub(amountIn, x); t.Cmp(left) > 0 {
			t = left
		}
		room := new(big.Int).Sub(limit, n)
		if most := new(big.Int).Quo(room, q); t.Cmp(most) > 0 {
			x.Add(x, most)
			n.Add(n, most.Mul(most, q))
			break
		}
		n.Add(n, new(big.Int).Mul(t, q))
		x.Add(x, t)
		if x.Cmp(amountIn) == 0 {
			break
		}
		prev = h
	}
	return x, n
}

// quote is the door's quote of the side: all of amountIn or nothing, the output floored once, its quote leg no less
// than the side's minimum fill (PropAMMFront._evaluate and _quoteTail).
func (b *fakeBook) quote(amountIn *big.Int) (*big.Int, error) {
	x, n := b.walk(amountIn)
	out := n.Quo(n, b.scale())
	if amountIn.Sign() <= 0 || x.Cmp(amountIn) != 0 || out.Sign() == 0 {
		return nil, errNoFill
	}
	leg := x
	if b.bid {
		leg = out
	}
	if b.minFill != nil && leg.Cmp(b.minFill) < 0 {
		return nil, errBelowMinimum
	}
	return out, nil
}

// top is the most the side fills at once (the door's quoteFillable of the front's most): 0 where it fills nothing.
func (b *fakeBook) top() *big.Int {
	x, _ := b.walk(bookHuge)
	if _, err := b.quote(x); err != nil {
		return new(big.Int)
	}
	return x
}

// seen is the side as the tracker's head read finds it: the direction it is of a pair whose base is token 0, a
// doorView holding its depth words and board exponent, and the board word beside it.
func (b *fakeBook) seen() (dir int, v DoorView, r rungRead) {
	v = zeroView()
	d0, d1 := b.depth()
	r = rungRead{board: [2]*big.Int{new(big.Int), new(big.Int)}, settings: new(big.Int), ok: true}
	if b.minFill != nil {
		field, _ := amount24(b.minFill)
		r.settings = shl(field, 160)
	}
	v.PairWord = big.NewInt(1 << 8)
	if b.bid {
		v.PairWord.Or(v.PairWord, shl(uint64(b.unitExp), 112))
		v.Depth[0], v.Depth[1], r.board[0] = d0, d1, b.board()
		return 0, v, r
	}
	v.PairWord.Or(v.PairWord, shl(uint64(b.unitExp), 120))
	v.Depth[2], v.Depth[3], r.board[1] = d0, d1, b.board()
	return 1, v, r
}

// edges is the side's rung boundaries: for each rung its memory has not used up, the cumulative input at which the
// walk leaves it, ascending (sizes for the door, as a concave walk's kinks).
func (b *fakeBook) edges() []*big.Int {
	scale := new(big.Int).Mul(pow10(b.sizeExp), b.unit())
	cursor := new(big.Int).Mul(new(big.Int).SetUint64(b.memory()), b.unit())
	var edges []*big.Int
	for _, size := range b.sizes {
		h := new(big.Int).Mul(new(big.Int).SetUint64(size), scale)
		if h.Cmp(cursor) <= 0 {
			continue
		}
		edges = append(edges, h.Sub(h, cursor))
	}
	return edges
}

// randomBook is a seeded side of 1 to 10 rungs: a WETH bid for USDC at about 3,000, or the ask for it. Its rungs
// may share a price (an equal offset, or the fence clipping several to one), its fill memory may sit inside a rung,
// exactly on a boundary, past whole rungs or past them all, or belong to an older post, and its output may be capped.
func randomBook(rng *rand.Rand, bid bool) *fakeBook {
	b := &fakeBook{bid: bid, sizeExp: uint(rng.Intn(3)), unitExp: uint(rng.Intn(4)), nonce: 1 + uint64(rng.Int63n(1<<40))}
	if bid {
		b.unitExp += 11
	}
	n := 1 + rng.Intn(10)
	if rng.Intn(6) == 0 {
		n = 1
	}
	size, off := uint64(0), uint64(0)
	for j := 0; j < n && size < 60_000; j++ {
		size += 1 + uint64(rng.Intn(5_000))
		if j > 0 && rng.Intn(3) > 0 {
			off += uint64(rng.Intn(600))
		}
		b.sizes, b.offsets = append(b.sizes, size), append(b.offsets, off)
	}
	// 3,000 USDC a WETH, in base units of the output per base unit of the input, times 1e36
	b.price = new(big.Int).Mul(big.NewInt(2_000+rng.Int63n(2_000)), pow10(24))
	if rng.Intn(3) == 0 {
		// the fence clips every rung before one of them to that one's price
		k := rng.Intn(len(b.sizes))
		ppm, d := big.NewInt(bookPPM), int64(b.offsets[k])
		if bid {
			b.lim = new(big.Int).Mul(b.price, big.NewInt(bookPPM-d))
			b.lim.Quo(b.lim, ppm)
		} else {
			b.lim = new(big.Int).Mul(b.price, ppm)
			b.lim.Quo(b.lim, big.NewInt(bookPPM-d))
		}
	}
	b.tag = b.nonce
	last := b.sizes[len(b.sizes)-1] * uint64(pow10(b.sizeExp).Int64())
	switch rng.Intn(8) {
	case 0, 1, 2: // inside a rung, or past some
		b.filled = uint64(rng.Int63n(int64(last)))
	case 3: // exactly on a rung's boundary: the rung is used up, the next untouched
		b.filled = b.sizes[rng.Intn(len(b.sizes))] * uint64(pow10(b.sizeExp).Int64())
	case 4: // an older post's memory: the side fills from its start
		b.tag, b.filled = bookNoMemory, uint64(rng.Int63n(int64(last)))
	case 5:
		if rng.Intn(4) == 0 { // past every rung: nothing left
			b.filled = last + uint64(rng.Intn(3))
		}
	}
	whole, _ := b.walk(bookHuge)
	_, n256 := b.walk(whole)
	full := n256.Quo(n256, b.scale())
	if full.Sign() > 0 {
		leg := whole
		if bid {
			leg = full
		}
		// an amount the listing's settings can hold
		_, b.minFill = amount24(new(big.Int).Rand(rng, new(big.Int).Add(new(big.Int).Quo(leg, big.NewInt(50)),
			big.NewInt(1))))
		if rng.Intn(5) == 0 {
			// the pool's room ends inside the side
			b.outBound = new(big.Int).Rand(rng, full)
		}
	}
	return b
}

// bookPool is a WETH/USDC pool as the tracker's sizing reads it, its last state's ladder for direction dir prev (none:
// a first refresh).
func bookPool(dir int, prev []Point) entity.Pool {
	p := entity.Pool{
		Tokens:   []*entity.PoolToken{{Address: simWETH, Decimals: 18}, {Address: simUSDC, Decimals: 6}},
		Reserves: entity.PoolReserves{"1000000000000000000000000", "1000000000000000"},
	}
	if len(prev) > 0 {
		var e Extra
		e.Ladders[dir] = prev
		extra, _ := json.Marshal(e)
		p.Extra = string(extra)
	}
	return p
}

// bookLadder is the ladder a refresh keeps of a side asked at sizes: the door's own answers, as the tracker collects
// them.
func bookLadder(b *fakeBook, sizes []*big.Int) []Point {
	outputs, ok := make([]*big.Int, len(sizes)), make([]bool, len(sizes))
	for i, size := range sizes {
		if out, err := b.quote(size); err == nil {
			outputs[i], ok[i] = out, true
		}
	}
	run, _ := collectClassedRun(sizes, outputs, ok, nil)
	return run
}

// bookGrid is the sizes the tracker asks a side at in a refresh that follows a state with ladder prev: its grid and
// the side's top, and with edges, the side's rung boundaries and its start over its minimum fill.
func bookGrid(b *fakeBook, prev []Point, edges bool) []*big.Int {
	dir := 1
	if b.bid {
		dir = 0
	}
	p := bookPool(dir, prev)
	reserve, _ := new(big.Int).SetString(p.Reserves[1-dir], 10)
	sizes := (&PoolTracker{}).probeSizes(p, dir, reserve)
	if top := b.top(); top.Sign() > 0 {
		sizes = withSize(sizes, top)
	}
	if edges {
		sizes = withEdges(sizes, b.edges(), true)
		var first Point
		if len(prev) > 0 {
			first = prev[0]
		}
		_, v, r := b.seen()
		sizes = overMinimum(sizes, minSize(v, dir, r, first))
	}
	return sizes
}

// refreshed is a side's ladder after two refreshes, the second sized from the first, with or without the rung
// boundaries.
func refreshed(b *fakeBook, edges bool) []Point {
	return bookLadder(b, bookGrid(b, bookLadder(b, bookGrid(b, nil, edges)), edges))
}

// bookSim is a simulator whose ladder for the book's direction is points.
func bookSim(t *testing.T, b *fakeBook, points []Point) (sim *PoolSimulator, tokenIn, tokenOut string) {
	t.Helper()
	ladders, tokenIn, tokenOut := [2][]Point{points, nil}, simWETH, simUSDC
	if !b.bid {
		ladders, tokenIn, tokenOut = [2][]Point{nil, points}, simUSDC, simWETH
	}
	// a custody no side of these outgrows
	p := simPool(t, ladders, time.Now().Unix())
	p.Reserves = entity.PoolReserves{"1000000000000000000000000000000", "1000000000000000000000000000000"}
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	return sim, tokenIn, tokenOut
}

// rungChain is trackedChain with listing 1's rungs in its words, as the front stores them: selling WETH, four rungs
// of which the fill memory used up the first and part of the second, so the walk changes rung at 0.87, 2.13 and 4.71
// WETH; buying with USDC, two rungs under an older post's memory, at 3,300 and 9,700 USDC.
func rungChain() (*fakeChain, [2][]*big.Int) {
	chain := trackedChain()
	l := chain.listings[1]
	bid := &fakeBook{bid: true, sizeExp: 3, unitExp: 13, sizes: []uint64{40, 137, 263, 521},
		offsets: []uint64{0, 0, 300, 900}, nonce: 5, tag: 5, filled: 50_000}
	ask := &fakeBook{sizeExp: 2, unitExp: 4, sizes: []uint64{3_300, 9_700}, offsets: []uint64{0, 500}, nonce: 6, tag: 4,
		filled: 1_234}
	l.view.PairWord = new(big.Int).Or(big.NewInt(1<<8), new(big.Int).Or(shl(13, 112), shl(4, 120)))
	l.view.Depth[0], l.view.Depth[1] = bid.depth()
	l.view.Depth[2], l.view.Depth[3] = ask.depth()
	l.boards = [2]*big.Int{bid.board(), ask.board()}
	l.sides = [2]fakeSide{
		{rungs: []fakeRung{{87e16, 3, 1e9}, {213e16, 2997, 1e12}, {471e16, 2990, 1e12}}, minOut: 1e6},
		{rungs: []fakeRung{{3_300e6, 333_000_333, 1}, {9_700e6, 332_000_000, 1}}, minOut: 1e14},
	}
	return chain, [2][]*big.Int{
		{big.NewInt(87e16), big.NewInt(213e16), big.NewInt(471e16)},
		{big.NewInt(3_300e6), big.NewInt(9_700e6)},
	}
}

// quotedSizes are the sizes the door was asked to quote in each direction, in the calls from index from on.
func quotedSizes(t *testing.T, n *node, from int) [2]map[string]bool {
	t.Helper()
	sizes := [2]map[string]bool{{}, {}}
	for _, c := range n.calls()[from:] {
		m, err := doorABI.MethodById(c.data)
		if len(c.data) < 4 || err != nil || m.Name != "quote" {
			continue
		}
		args, err := m.Inputs.Unpack(c.data[4:])
		require.NoError(t, err)
		dir := 0
		if args[0] == any(testUSDC) {
			dir = 1
		}
		sizes[dir][args[2].(*big.Int).String()] = true
	}
	return sizes
}

// The minimum fill is read from the listing's settings word as the front packs it, and the size over it is 1/1024 over
// the input itself with the quote in, and with the base in 1/256 over the one that pays it at the last ladder's first
// point.
func TestMinSize(t *testing.T) {
	assert.Zero(t, minFill(nil).Sign())
	assert.Equal(t, big.NewInt(50e6), minFill(shl(5|7<<18, 160)), "mantissa 5, exponent 7")
	all := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	all.Xor(all, shl(1<<24-1, 160))
	assert.Zero(t, minFill(all).Sign(), "no other bit of the word is read")
	field, amount := amount24(big.NewInt(123_456_789))
	assert.Equal(t, big.NewInt(123_456_000), amount)
	assert.Equal(t, amount, minFill(shl(field, 160)))

	v := zeroView()
	v.PairWord = big.NewInt(1 << 8) // the base is token 0: direction 0 has the base in
	r := rungRead{settings: shl(5|7<<18, 160), ok: true}
	assert.Equal(t, big.NewInt(50_048_829), minSize(v, 1, r, Point{}), "the quote in: 1/1024 over the input itself")
	assert.Nil(t, minSize(v, 0, r, Point{}), "the base in, no ladder yet")
	// 0.03 WETH paid 90.000001 USDC: 50 USDC takes at most 50e6 * 3e16 / 90000001, 16666666481481484 rounded up
	first := Point{uint256.NewInt(3e16), uint256.NewInt(90_000_001)}
	assert.Equal(t, bi("16731770647424771"), minSize(v, 0, r, first), "1/256 over it")
	v.PairWord = new(big.Int) // the base is token 1
	assert.Equal(t, big.NewInt(50_048_829), minSize(v, 0, r, Point{}))
	assert.Nil(t, minSize(v, 0, rungRead{settings: new(big.Int), ok: true}, first), "no minimum")
	assert.Nil(t, minSize(v, 0, rungRead{settings: r.settings}, first), "no storage read")

	sizes := []*big.Int{big.NewInt(1), big.NewInt(50e6), big.NewInt(100e6)}
	assert.Equal(t, []*big.Int{big.NewInt(60e6), big.NewInt(100e6)}, overMinimum(slices.Clone(sizes), big.NewInt(60e6)))
	assert.Equal(t, sizes, overMinimum(slices.Clone(sizes), nil))
	assert.Equal(t, sizes, overMinimum(slices.Clone(sizes), maxPointInput), "past the most the front takes")
}

// With the size over the minimum fill the ladder starts a little over where the listing does: with the quote in from
// the first refresh, with the base in within a few refreshes at an input the door fills 1/512 under and refuses about
// 1/200 under. Without it the ladder starts at the grid's first size the door fills, and every smaller fill goes
// unquoted.
func TestLadderStartsAtTheMinimumFill(t *testing.T) {
	rng := rand.New(rand.NewSource(41))
	var asks, bids int
	var before, after float64
	for trial := range 600 {
		b := randomBook(rng, trial%2 == 0)
		b.outBound = nil
		if b.minFill == nil || b.minFill.Sign() == 0 {
			continue
		}
		old := refreshed(b, false)
		points := bookLadder(b, bookGrid(b, nil, true))
		if len(old) == 0 || len(points) == 0 {
			continue
		}
		least := new(big.Int).Rsh(b.minFill, 10)
		least.Add(least, b.minFill).Add(least, big.NewInt(1))
		if b.bid {
			for range 3 {
				points = bookLadder(b, bookGrid(b, points, true))
			}
			x := points[0][0].ToBig()
			_, err := b.quote(new(big.Int).Sub(x, new(big.Int).Rsh(x, 9)))
			require.NoError(t, err, "trial %d: 1/512 under the first point, %s", trial, x)
			// 1/200 less, and what one unit of the minimum costs: it is paid in whole units
			under := new(big.Int).Sub(x, new(big.Int).Quo(x, big.NewInt(200)))
			under.Sub(under, new(big.Int).Quo(x, b.minFill)).Sub(under, big.NewInt(2))
			if _, err := b.quote(under); under.Sign() > 0 {
				require.ErrorIs(t, err, errBelowMinimum, "trial %d: the ladder starts at %s and the door fills %s", trial,
					x, under)
			}
			least = x
			bids++
		} else {
			if _, err := b.quote(least); err != nil {
				continue // the rungs pay nothing for it
			}
			require.Equal(t, least, points[0][0].ToBig(), "trial %d: the ladder starts 1/1024 over the minimum", trial)
			asks++
		}
		was, _ := new(big.Rat).SetFrac(old[0][0].ToBig(), least).Float64()
		now, _ := new(big.Rat).SetFrac(points[0][0].ToBig(), least).Float64()
		before, after = before+was, after+now
	}
	assert.Greater(t, asks, 150)
	assert.Greater(t, bids, 150)
	t.Logf("%d sides: the first point is %.2f times the least fill in the mean on the grid as before, %.4f with the "+
		"size over the minimum", asks+bids, before/float64(asks+bids), after/float64(asks+bids))
}

// A route planned at a ladder's first point still fills where a little less arrives: with the quote in, a unit less
// than the point is no less than the minimum, one of the grid's own sizes (1 USDC) included, and with the base in 1/512
// less still pays it.
func TestLadderLeavesRoomOverTheMinimumFill(t *testing.T) {
	for _, usdc := range []uint64{1, 50} {
		chain, _ := rungChain()
		l := chain.listings[1]
		l.settings = shl(usdc|6<<18, 160)
		l.sides[0].minOut, l.minIn[1] = int64(usdc*1e6), int64(usdc*1e6)
		n := chain.node(t, 1234)
		e := extraOf(t, track(t, n, track(t, n, listed(t, n))))
		in := e.Ladders[1][0][0].ToBig()
		_, err := chain.quoteAt(l, 1, new(big.Int).Sub(in, big.NewInt(1)), n.time, 1234)
		assert.NoError(t, err, "a minimum of %d USDC: a unit under the first point, %s", usdc, in)
		in = e.Ladders[0][0][0].ToBig()
		_, err = chain.quoteAt(l, 0, new(big.Int).Sub(in, new(big.Int).Rsh(in, 9)), n.time, 1234)
		assert.NoError(t, err, "a minimum of %d USDC: 1/512 under the first point, %s", usdc, in)
	}
}

// The tracker reads the minimum fill in the head read's storage call and starts each ladder a little over it: over 50
// USDC with the quote in, and with the base in, from the second refresh, over the least WETH that pays 50 USDC.
func TestTrackerStartsTheLadderAtTheMinimumFill(t *testing.T) {
	chain, _ := rungChain()
	l := chain.listings[1]
	l.settings = shl(5|7<<18, 160)
	l.sides[0].minOut, l.minIn[1] = 50e6, 50e6
	n := chain.node(t, 1234)
	p := track(t, n, listed(t, n))
	e := extraOf(t, p)
	assert.Equal(t, "50048829", e.Ladders[1][0][0].Dec(), "the quote in starts 1/1024 over the minimum")
	assert.Greater(t, e.Ladders[0][0][0].Uint64(), uint64(17e15), "the base in starts on the grid at first")

	multis := len(n.multis)
	e = extraOf(t, track(t, n, p))
	first := e.Ladders[0][0]
	assert.GreaterOrEqual(t, first[1].Uint64(), uint64(50e6))
	_, err := l.sides[0].quote(new(big.Int).Sub(first[0].ToBig(), new(big.Int).Rsh(first[0].ToBig(), 7)))
	assert.ErrorIs(t, err, errBelowMinimum, "1/128 less pays under the minimum")

	// under an implementation not listed the settings are not read: the grid as it was
	other, _ := rungChain()
	other.listings[1].settings, other.listings[1].minIn[1] = l.settings, 50e6
	other.impl = common.HexToAddress("0x6000000000000000000000000000000000000002")
	m := other.node(t, 1234)
	q := listed(t, m)
	from := len(m.calls())
	track(t, m, q)
	assert.False(t, quotedSizes(t, m, from)[1]["50048829"])
	// and the read is no request of its own
	plain := trackedChain()
	plain.listings[1].sides = l.sides
	k := plain.node(t, 1234)
	r := track(t, k, listed(t, k))
	kMultis := len(k.multis)
	track(t, k, r)
	assert.Equal(t, len(k.multis)-kMultis, len(n.multis)-multis)
}

// A credit listing's ladder starts at its minimum fill too. Without that size, a minimum near the depth leaves the
// grid one passing point, and the listing quotes that exact input only.
func TestCreditListingStartsTheLadderAtTheMinimumFill(t *testing.T) {
	chain := rungEthChain(true)
	l := chain.listings[1]
	l.settings = shl(5|7<<18, 160)
	l.sides[0].minOut, l.minIn[1] = 50e6, 50e6
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := ethConfig(st.URL)
	p := ethListed(t, n, cfg)
	before := len(n.calls())
	ethTrack(t, n, cfg, p)
	assert.True(t, quotedSizes(t, n, before)[1]["50048829"], "the quote in: 1/1024 over the minimum is asked")
}

// rungEthChain is rungChain's listing 1 under the Ethereum config, with a credit mode where credit is set (as
// creditChain's: its WETH-in side routed past 2 WETH).
func rungEthChain(credit bool) *fakeChain {
	rung, _ := rungChain()
	chain := creditChain()
	if !credit {
		chain = ethChain()
	}
	l, r := chain.listings[1], rung.listings[1]
	l.view.PairWord, l.view.Depth, l.boards, l.sides = r.view.PairWord, r.view.Depth, r.boards, r.sides
	return chain
}

// A listing with a credit mode asks no rung sizes: it takes one fill a route whatever the state says, so the rung
// middles buy it nothing, and each size there costs a plan and its steps beside its quote. A listing without one takes the
// new grid, which is larger. On an implementation its front doesn't name, neither is asked a size.
func TestCreditListingKeepsTheOldGrid(t *testing.T) {
	// the sizes a refresh asks the door at, per direction, on an implementation
	askedSizes := func(credit bool, impl common.Address) [2]map[string]bool {
		chain := rungEthChain(credit)
		chain.impl = impl
		n := builderNode(t, chain, 1234)
		st := newStateServer(t)
		st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
		cfg := ethConfig(st.URL)
		p := ethListed(t, n, cfg)
		before := len(n.calls())
		ethTrack(t, n, cfg, p)
		return quotedSizes(t, n, before)
	}
	custody, routed := askedSizes(false, common.Address{}), askedSizes(true, common.Address{})
	for dir := range 2 {
		assert.NotEmpty(t, routed[dir])
		assert.LessOrEqual(t, len(routed[dir]), 22, "direction %d: a credit listing stays at the old grid's most", dir)
		assert.Greater(t, len(custody[dir]), len(routed[dir]), "direction %d: a custody listing takes the new grid", dir)
		for _, credit := range []bool{false, true} {
			assert.Empty(t, askedSizes(credit, common.HexToAddress("0x6000000000000000000000000000000000000002"))[dir])
		}
	}
}

// A side whose words don't say its levels, the last of them far from the depth that the door answers, keeps the grid: its
// state quotes what the door pays at the grid's sizes.
func TestASideItsWordsDontSayKeepsTheGrid(t *testing.T) {
	chain, ends := rungChain()
	l := chain.listings[1]
	l.settings = shl(5|7<<18, 160)
	l.sides[0].minOut, l.minIn[1] = 50e6, 50e6
	n := chain.node(t, 1234)
	p := listed(t, n)
	from := len(n.calls())
	p = track(t, n, p)
	grid := quotedSizes(t, n, from)
	p = track(t, n, track(t, n, p))
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	for dir, tokens := range [2][2]string{{simWETH, simUSDC}, {simUSDC, simWETH}} {
		asked := 0
		for size := range grid[dir] {
			x := bigOf(size)
			paid, err := chain.quoteAt(l, dir, x, n.time, 1234)
			if err != nil || x.Cmp(ends[dir][len(ends[dir])-1]) >= 0 {
				continue
			}
			got, err := calc(sim, tokens[0], tokens[1], x, nil)
			require.NoError(t, err, "direction %d: %s", dir, x)
			out := got.TokenAmountOut.Amount
			assert.True(t, out.Cmp(paid) <= 0 && within(out, paid, 13), "direction %d: %s quotes %s, the door pays %s", dir, x, out, paid)
			asked++
		}
		assert.Greater(t, asked, 2)
	}
}

// The top size asked is under the door's depth, so the ladder never quotes a fill of all of it; a size past the depth,
// a route's, stays.
func TestUnderDepth(t *testing.T) {
	sizes := func(v ...int64) (s []*big.Int) {
		for _, x := range v {
			s = append(s, big.NewInt(x))
		}
		return s
	}
	got := underDepth(sizes(1000, 1023000, 1024000, 5000000), big.NewInt(1024000))
	assert.Equal(t, sizes(1000, 1023000, 5000000), got)
	assert.Equal(t, sizes(1000, 1023000), underDepth(sizes(1000, 1023500, 1024000), big.NewInt(1024000)))
	assert.Equal(t, sizes(1000), underDepth(sizes(1000), nil))
}
