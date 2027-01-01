package tracker

import (
	"slices"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// tickWalk is what a read knows of the ticks from the words read so far: the ticks set in each side's two bitmaps.
type tickWalk struct {
	exec, loans [2][]int32
}

// ticks are the ticks set so far in either side's limit-order bitmap, and those ones with the ticks sharing their
// version words.
func (t *tickWalk) ticks() (ticks, shared []int32) {
	ticks = union(t.exec[0], t.exec[1])
	for _, tick := range ticks {
		shared = append(shared, tick, tick^1)
	}
	return ticks, union(shared)
}

// slots are the slots to read next: the bitmap words below the ones read, and for every tick known, its cell's idle
// word, its version word, and its buckets or loans at the version that word names. Until the word is read they are
// asked at version 0, a tick's first, which saves a round trip when it holds.
func (t *tickWalk) slots(w *words) []uint256.Int {
	out := t.bitmaps(w)
	ticks, exec := t.ticks()
	span := func(first uint256.Int, n uint64) {
		for k := range n {
			out = append(out, add(&first, k))
		}
	}
	for _, tick := range ticks {
		cell := flipCellSlot(tick)
		span(add(&cell, cellIdleSlot), 1)
	}
	for side := range 2 {
		for _, tick := range exec {
			versions := execVersionsSlot(side, tick)
			span(versions, 1)
			lent, _ := leg(w.word(&versions), tick, true)
			dead, _ := leg(w.word(&versions), tick, false)
			span(execBucketSlot(side, true, tick, lent), bucketWords)
			span(execBucketSlot(side, false, tick, dead), bucketWords)
		}
		for _, tick := range t.loans[side] {
			version := tickVersionSlot(side, tick)
			span(version, 1)
			span(tickDataSlot(side, tick, w.word(&version).Uint64()), tickDataWords)
		}
	}
	slices.SortFunc(out, func(a, b uint256.Int) int { return a.Cmp(&b) })
	return slices.DeleteFunc(slices.Compact(out), func(s uint256.Int) bool { return w.has(&s) })
}

// readAhead are the slots prev's ticks were found in and read from. Asked with the first words, they let a read whose
// ticks did not move skip the levels below the bitmaps' roots. They only fill the cache: the state is still assembled
// from what this block's bitmaps name.
func readAhead(prev *unipoolv3.State) (slots []uint256.Int) {
	var t tickWalk
	var held [2]map[int32]unipoolv3.ExecTick
	words := func(side int, exec bool, tick int32) {
		base, index := bitmapBase(side, exec), indexOfTick(tick)
		slots = append(slots, add(&base, bitmapSlotMid+index>>16), element(&base, 0, *uint256.NewInt(index >> 8)))
	}
	span := func(first uint256.Int, n uint64) {
		for k := range n {
			slots = append(slots, add(&first, k))
		}
	}
	for side := range 2 {
		held[side] = map[int32]unipoolv3.ExecTick{}
		for _, e := range prev.Exec[side].Ticks {
			held[side][e.Tick] = e
			if e.Populated {
				t.exec[side] = append(t.exec[side], e.Tick)
				words(side, true, e.Tick)
			}
		}
		for _, l := range prev.Loans[side] {
			words(side, false, l.Tick)
			span(tickVersionSlot(side, l.Tick), 1)
		}
	}
	ticks, exec := t.ticks()
	for _, tick := range ticks {
		cell := flipCellSlot(tick)
		span(add(&cell, cellIdleSlot), 1)
	}
	for side := range 2 {
		for _, tick := range exec {
			e := held[side][tick] // a tick prev lacks held nothing, at version 0
			span(execVersionsSlot(side, tick), 1)
			span(execBucketSlot(side, true, tick, e.Lent.Version), bucketWords)
			span(execBucketSlot(side, false, tick, e.Dead.Version), bucketWords)
		}
	}
	return slots
}

// bitmaps walks the four bitmaps down over the words read so far: a set top bit names a mid word (the home region's is
// always searched), a set mid bit a word of ticks. It records the set ticks of the words read and returns the slots of
// the words to read.
func (t *tickWalk) bitmaps(w *words) (slots []uint256.Int) {
	bits := func(slot uint256.Int) (set []uint64) {
		slots = append(slots, slot)
		for v := *w.word(&slot); !v.IsZero(); {
			bit := uint64(v.BitLen() - 1)
			set = append(set, bit)
			v[bit/64] &^= 1 << (bit % 64)
		}
		return set
	}
	ticks := func(base uint256.Int) (set []int32) {
		for _, region := range append(bits(add(&base, bitmapSlotTop)), homeRegion) {
			for _, mid := range bits(add(&base, bitmapSlotMid+region)) {
				for _, bit := range bits(element(&base, 0, *uint256.NewInt(region<<8 | mid))) {
					set = append(set, tickOfIndex(region<<16|mid<<8|bit))
				}
			}
		}
		return union(set)
	}
	for side := range 2 {
		t.exec[side], t.loans[side] = ticks(bitmapBase(side, true)), ticks(bitmapBase(side, false))
	}
	return slots
}

// assemble builds the grids and the cells from the words read (every slot slots named is read), ascending by tick. A
// tick sharing a set tick's version word is kept when its tags or buckets are not zero, though its bits are clear.
func (t *tickWalk) assemble(w *words, st *unipoolv3.State) {
	from := func(first uint256.Int) func(uint64) *uint256.Int { return w.from(&first) }
	ticks, exec := t.ticks()
	for _, tick := range ticks {
		c := unipoolv3.CellAt{Tick: tick}
		if decodeCell(from(flipCellSlot(tick)), &c.Cell); c.Cell != (unipoolv3.FlipCell{}) {
			st.Cells = append(st.Cells, c)
		}
	}
	for side := range 2 {
		for _, tick := range exec {
			versions := execVersionsSlot(side, tick)
			e := unipoolv3.ExecTick{Tick: tick, Populated: slices.Contains(t.exec[side], tick)}
			e.Lent.Version, e.Lent.Tag = leg(w.word(&versions), tick, true)
			decodeBucket(from(execBucketSlot(side, true, tick, e.Lent.Version)), &e.Lent.Bucket)
			e.Dead.Version, e.Dead.Tag = leg(w.word(&versions), tick, false)
			decodeBucket(from(execBucketSlot(side, false, tick, e.Dead.Version)), &e.Dead.Bucket)
			if (e != unipoolv3.ExecTick{Tick: tick}) {
				st.Exec[side].Ticks = append(st.Exec[side].Ticks, e)
			}
		}
		for _, tick := range t.loans[side] {
			version := tickVersionSlot(side, tick)
			l := unipoolv3.LoanTick{Tick: tick}
			decodeTickData(from(tickDataSlot(side, tick, w.word(&version).Uint64())), &l.Data)
			st.Loans[side] = append(st.Loans[side], l)
		}
	}
}

// union is every tick of lists, ascending, each once.
func union(lists ...[]int32) []int32 {
	out := slices.Concat(lists...)
	slices.Sort(out)
	return slices.Compact(out)
}
