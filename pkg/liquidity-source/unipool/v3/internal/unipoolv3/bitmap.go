//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"math/bits"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// UniPoolBitmap over a grid's Populated bits, and solady's
// LibBit.fls/ffs it searches with.
//
// A pair keeps one UniPoolBitmap per grid (TokenStorage.execBitmap, tickBitmap): the flat map words
// map[index >> 8], the region summaries mid[index >> 16] and the region mask top, at index
// tickmath.BitmapIndex(tick). The state holds none of the three: they are a function of which ticks are Populated. The ports below read them as that function (mapWord, midWord, topWord) and
// otherwise follow the assembly line by line, so a search returns what the pair's returns on the same Populated
// set. Every index is below 2^24, the domain the callers keep (an index from BitmapIndex, or a search's result).

// bitmapNotFound is UniPoolBitmap.NOT_FOUND, type(uint256).max: an index is below 2^24, so
// the uint64 maximum stands for it.
const bitmapNotFound = ^uint64(0)

// homeRegion is UniPoolBitmap.HOME_REGION: the region top never records.
const homeRegion = 0x80

// bitmap is a grid seen as its UniPoolBitmap: its ticks ascending, each with its bit. *ExecGrid and *LoanGrid are
// one (TokenStorage.execBitmap and tickBitmap).
type bitmap interface {
	// bitmapLen is the number of ticks the grid holds.
	bitmapLen() int
	// bitmapAt is the i-th tick, ascending, and whether its bit is set.
	bitmapAt(i int) (tick int32, populated bool)
	// setPopulated sets or clears a tick's bit, inserting the tick (all else zero) when it is absent and set.
	setPopulated(tick int32, populated bool)
}

// bitmapSet sets index's bit. Its map word gains the bit; its mid bit and its region's top bit, which set writes
// only when the word was empty, are the function of the map words mapWord/midWord/topWord read: marking
// index's tick Populated writes all three.
//
// port of UniPoolBitmap.set.
func bitmapSet(b bitmap, index uint64) {
	b.setPopulated(tickmath.TickFromIndex(index), true)
}

// bitmapUnset clears index's bit. Its mid bit and its region's top bit, which unset clears only when the word or
// the region empties, follow from the map words as in bitmapSet.
//
// port of UniPoolBitmap.unset.
func bitmapUnset(b bitmap, index uint64) {
	b.setPopulated(tickmath.TickFromIndex(index), false)
}

// findLastSet is the highest set index in [floorIndex, upTo], or bitmapNotFound.
//
// port of UniPoolBitmap.findLastSet.
func findLastSet(b bitmap, upTo, floorIndex uint64) uint64 {
	wordIndex := upTo >> 8
	word := mapWord(b, wordIndex)
	var region uint64
	var mid uint256.Int
	// word := and(word, shr(and(not(upTo), 0xff), not(0))): the word's bits at or below upTo's
	var mask uint256.Int
	mask.SetAllOne()
	mask.Rsh(&mask, uint(^upTo&0xff))
	word.And(&word, &mask)
	if word.IsZero() {
		// mid[region], keeping the region's words strictly below wordIndex: and(mid, sub(shl(and(wordIndex, 0xff), 1), 1))
		region = upTo >> 16
		mid = midWord(b, region)
		var below uint256.Int
		below.SetOne()
		below.Lsh(&below, uint(wordIndex&0xff))
		below.SubUint64(&below, 1)
		mid.And(&mid, &below)
	}
	if word.IsZero() {
		if mid.IsZero() {
			floorRegion := floorIndex >> 16
			if floorRegion >= region {
				return bitmapNotFound
			}
			// regions = (b.top | HOME_BIT) & ~(type(uint256).max << region) & (type(uint256).max << floorRegion)
			regions := topWord(b)
			setBit(&regions, homeRegion)
			var m uint256.Int
			m.SetAllOne()
			m.Lsh(&m, uint(region))
			m.Not(&m)
			regions.And(&regions, &m)
			m.SetAllOne()
			m.Lsh(&m, uint(floorRegion))
			regions.And(&regions, &m)
			for {
				if regions.IsZero() {
					return bitmapNotFound
				}
				region = fls(&regions)
				flipBit(&regions, region)
				mid = midWord(b, region)
				if !mid.IsZero() {
					break
				}
			}
		}
		// the mid invariant guarantees the word is nonzero
		wordIndex = (region << 8) | fls(&mid)
		word = mapWord(b, wordIndex)
	}
	index := (wordIndex << 8) | fls(&word)
	if index < floorIndex {
		index = bitmapNotFound
	}
	return index
}

// findFirstSet is the lowest set index in [from, ceilIndex], or bitmapNotFound.
//
// port of UniPoolBitmap.findFirstSet.
func findFirstSet(b bitmap, from, ceilIndex uint64) uint64 {
	wordIndex := from >> 8
	word := mapWord(b, wordIndex)
	var region uint64
	var mid uint256.Int
	// word := and(word, shl(and(from, 0xff), not(0))): the word's bits at or above from's
	var mask uint256.Int
	mask.SetAllOne()
	mask.Lsh(&mask, uint(from&0xff))
	word.And(&word, &mask)
	if word.IsZero() {
		// mid[region], keeping the region's words strictly above wordIndex: shl(above, shr(above, mid)), a shift by
		// 256 (the region's last word) yielding 0
		region = from >> 16
		above := (wordIndex & 0xff) + 1
		mid = midWord(b, region)
		mid.Rsh(&mid, uint(above))
		mid.Lsh(&mid, uint(above))
	}
	if word.IsZero() {
		if mid.IsZero() {
			ceilRegion := ceilIndex >> 16
			if ceilRegion <= region {
				return bitmapNotFound
			}
			// regions = (b.top | HOME_BIT) & (type(uint256).max << (region + 1)) & (type(uint256).max >> (255 - ceilRegion))
			regions := topWord(b)
			setBit(&regions, homeRegion)
			var m uint256.Int
			m.SetAllOne()
			m.Lsh(&m, uint(region+1))
			regions.And(&regions, &m)
			m.SetAllOne()
			m.Rsh(&m, uint(checkedSub64(255, ceilRegion)))
			regions.And(&regions, &m)
			for {
				if regions.IsZero() {
					return bitmapNotFound
				}
				region = ffs(&regions)
				flipBit(&regions, region)
				mid = midWord(b, region)
				if !mid.IsZero() {
					break
				}
			}
		}
		// the mid invariant guarantees the word is nonzero
		wordIndex = (region << 8) | ffs(&mid)
		word = mapWord(b, wordIndex)
	}
	index := (wordIndex << 8) | ffs(&word)
	if index > ceilIndex {
		index = bitmapNotFound
	}
	return index
}

// searchStart is where a search from `from` toward `to` (down: to lower indices) can start: `from`, or the near end
// of the nearest populated word past from's; bitmapNotFound only when no bit between the two is set.
//
// port of UniPoolBitmap.searchStart.
func searchStart(b bitmap, from, to uint64, down bool) uint64 {
	region := from >> 16
	var words, mid, regions uint256.Int
	// the words of from's region from its word on, that word included: it is not read
	wordBit := (from >> 8) & 0xff
	words.SetAllOne()
	words.Lsh(&words, uint(wordBit))
	if down {
		words.SetAllOne()
		words.Rsh(&words, uint(wordBit^0xff))
	}
	// HOME, which top omits, reads its mid word first; any other region reads top first
	near := region
	if region == homeRegion {
		mid = midWord(b, homeRegion)
		mid.And(&mid, &words)
		near = region + 1
		if down {
			near = region - 1
		}
	}
	// the candidate regions left between the bounds: top | HOME_BIT over [lo, hi]
	if mid.IsZero() {
		lo := near
		hi := to >> 16
		if down {
			lo = hi
			hi = near
		}
		if !(lo > hi) { //nolint:staticcheck // the source's own condition
			regions = topWord(b)
			setBit(&regions, homeRegion)
			var span, m uint256.Int
			span.SetAllOne()
			span.Rsh(&span, uint(hi^0xff))
			m.SetAllOne()
			m.Lsh(&m, uint(lo))
			span.And(&span, &m)
			regions.And(&regions, &span)
		}
	}
	for mid.IsZero() {
		if regions.IsZero() {
			return bitmapNotFound
		}
		n := nearest(&regions, down)
		r := fls(&n)
		// region r, nearest first and once: its mid word, cut to words in from's region; region then steps to r
		flipBit(&regions, r)
		mid = midWord(b, r)
		if r == region {
			mid.And(&mid, &words)
		}
		region = r
	}
	n := nearest(&mid, down)
	start := (region << 16) | (fls(&n) << 8)
	// the word's near end, its top bit going down; from itself in from's own word
	if down {
		start |= 0xff
	}
	if down != (start < from) {
		start = from
	}
	return start
}

// nearest is x going down, its lowest bit alone going up: either way fls finds the nearest bit.
//
// port of UniPoolBitmap._nearest.
func nearest(x *uint256.Int, down bool) uint256.Int {
	z := *x
	if !down {
		// x & -x isolates the lowest bit
		var neg uint256.Int
		neg.Neg(x)
		z.And(x, &neg)
	}
	return z
}

// fls is the index of x's most significant bit, 256 for x == 0.
//
// port of solady LibBit.fls: the assembly's binary search and de Bruijn lookup compute exactly the
// most significant bit's index, which is the bit length less one, and `shl(8, iszero(x))` for zero.
func fls(x *uint256.Int) uint64 {
	if x.IsZero() {
		return 256
	}
	return uint64(x.BitLen() - 1)
}

// ffs is the index of x's least significant bit, 256 for x == 0.
//
// port of solady LibBit.ffs: the assembly isolates the lowest bit and reads its index from two de
// Bruijn lookups, the count of trailing zeros; for zero the first lookup's top nibble gives 256 and the second 0.
func ffs(x *uint256.Int) uint64 {
	for i := 0; i < 4; i++ {
		if x[i] != 0 {
			return uint64(64*i + bits.TrailingZeros64(x[i]))
		}
	}
	return 256
}

// mapWord is the storage word map[wordIndex] (LibBitmap's flat words, at keccak256(wordIndex, b.slot)): bit
// i & 0xff of word i >> 8 set exactly for the Populated ticks. No tick has an index from 2^24 up, so a word past
// 0xffff is zero.
func mapWord(b bitmap, wordIndex uint64) uint256.Int {
	var w uint256.Int
	if wordIndex > 0xffff {
		return w
	}
	orPopulated(b, wordIndex<<8, wordIndex<<8|0xff, 0, &w)
	return w
}

// midWord is the storage word mid[region] (b.slot + 2 + region): bit w set exactly when map word region<<8 | w is
// not zero. No tick has an index from 2^24 up, so a region past 0xff is zero (the pair's mid array ends there).
func midWord(b bitmap, region uint64) uint256.Int {
	var w uint256.Int
	if region > 0xff {
		return w
	}
	orPopulated(b, region<<16, region<<16|0xffff, 8, &w)
	return w
}

// topWord is the storage word top (b.slot + 1): bit r set exactly when mid[r] is not zero, for every region but
// homeRegion, which it never records.
func topWord(b bitmap) uint256.Int {
	var w uint256.Int
	orPopulated(b, 0, 0xffffff, 16, &w)
	clearBit(&w, homeRegion)
	return w
}

// orPopulated sets, in w, bit (index >> shift) & 0xff of every Populated tick whose index lies in [lo, hi]. The
// index map is strictly decreasing on each side of 0x8000 (BitmapIndex): an index range on one side is the tick
// range [TickFromIndex(hi), TickFromIndex(lo)], found by a binary search of the ascending ticks.
func orPopulated(b bitmap, lo, hi uint64, shift uint, w *uint256.Int) {
	if lo < 0x8000 && hi >= 0x8000 {
		orPopulated(b, lo, 0x7fff, shift, w)
		orPopulated(b, 0x8000, hi, shift, w)
		return
	}
	loTick, hiTick := tickmath.TickFromIndex(hi), tickmath.TickFromIndex(lo)
	n := b.bitmapLen()
	for i := lowerTick(b, loTick); i < n; i++ {
		tick, populated := b.bitmapAt(i)
		if tick > hiTick {
			break
		}
		if populated {
			setBit(w, (tickmath.BitmapIndex(tick)>>shift)&0xff)
		}
	}
}

// lowerTick is the position of the first tick at or above `tick` in the ascending grid.
func lowerTick(b bitmap, tick int32) int {
	lo, hi := 0, b.bitmapLen()
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if t, _ := b.bitmapAt(mid); t < tick {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// setBit, clearBit and flipBit write bit i (< 256) of w.
func setBit(w *uint256.Int, i uint64)   { w[i/64] |= 1 << (i % 64) }
func clearBit(w *uint256.Int, i uint64) { w[i/64] &^= 1 << (i % 64) }
func flipBit(w *uint256.Int, i uint64)  { w[i/64] ^= 1 << (i % 64) }

// checkedSub64 is Solidity's checked uint256 `a - b` on operands below 2^64: Panic(0x11) when b > a.
func checkedSub64(a, b uint64) uint64 {
	if b > a {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return a - b
}

func (g *ExecGrid) bitmapLen() int { return len(g.Ticks) }

func (g *ExecGrid) bitmapAt(i int) (int32, bool) { return g.Ticks[i].Tick, g.Ticks[i].Populated }

func (g *ExecGrid) setPopulated(tick int32, populated bool) {
	i, ok := g.find(tick)
	if !ok {
		if !populated {
			// an absent tick's bit is already clear
			return
		}
		g.insert(i, tick)
	}
	g.Ticks[i].Populated = populated
}

func (g *LoanGrid) bitmapLen() int { return len(g.Ticks) }

func (g *LoanGrid) bitmapAt(i int) (int32, bool) { return g.Ticks[i].Tick, g.Ticks[i].Populated }

func (g *LoanGrid) setPopulated(tick int32, populated bool) {
	lo, hi := 0, len(g.Ticks)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if g.Ticks[mid].Tick < tick {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo == len(g.Ticks) || g.Ticks[lo].Tick != tick {
		if !populated {
			return
		}
		g.Ticks = append(g.Ticks, LoanTick{})
		copy(g.Ticks[lo+1:], g.Ticks[lo:])
		g.Ticks[lo] = LoanTick{Tick: tick}
	}
	g.Ticks[lo].Populated = populated
}

var (
	_ bitmap = (*ExecGrid)(nil)
	_ bitmap = (*LoanGrid)(nil)
)
