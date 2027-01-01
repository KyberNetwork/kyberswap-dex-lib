package tracker

import (
	"fmt"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// tickSource is where one of the pair's events names a tick: topic index topic (> 0), else data word word; the value is
// a TickId (the tick in its top 24 bits) when tickID, else an int24.
type tickSource struct {
	event  string
	topic0 common.Hash
	topic  int
	word   int
	tickID bool
}

// tickSources are the pair's tick-naming events: a tick's storage becomes nonzero only in a transaction that logs one.
var tickSources = [...]tickSource{
	{event: "OrderPlaced", topic0: common.HexToHash("0xe73017f2fabf0bbff329037d9d2122f2f7ed3259615f5f14b231263e9e4db633"), word: 2, tickID: true},
	{event: "OrderCancelled", topic0: common.HexToHash("0xad68cac393f7e2ce613355982ef7a5adc1d38bcbe9500b3bd31daecc37247893"), word: 0, tickID: true},
	{event: "OrderFilled", topic0: common.HexToHash("0xddcf734117ac55fb6c556a9c19b580e8aa8c89be5ad4838462f6965568865e1a"), topic: 1, tickID: true},
	{event: "OrderFlipped", topic0: common.HexToHash("0x7797b54d2140319b3c32233b120a7eb3f5542c5fee90acfbb04d18556b6bb448"), topic: 1},
	{event: "FlipCellUpdated", topic0: common.HexToHash("0x7fd941fd332a5ab2107b77aaef158f24a07dcea0ffce6db607462683e82e38f4"), topic: 1},
	{event: "LiquidityDeposited", topic0: common.HexToHash("0x9ebc87034089ff77fb6762f82e2dd4ee9b6d444420098beaee21c64f930d93ad"), topic: 2},
	{event: "LiquidityRedeemed", topic0: common.HexToHash("0x099c13021039084534c8d92d1bacac5f2ecf1e98f6320c46b128425ff8b1997c"), topic: 2},
	{event: "LiquidityTransferred", topic0: common.HexToHash("0xc8fb24ca917ee5e56185d867ba0318bf4e08ae273ec78dacc03494dc1f800a05"), topic: 3},
	{event: "ExecBucketUpdated", topic0: common.HexToHash("0xcf6a1ff36466eb7a4ce22d64e790023a5cd60703a5270709c11daab06d7ce3ea"), topic: 1, tickID: true},
	{event: "ExecBucketPotUpdated", topic0: common.HexToHash("0x858216cbc382e424c492c3b39a45dbfd27887bcc82930bb50ae28978f529702a"), topic: 1, tickID: true},
	{event: "ExecBucketRescaled", topic0: common.HexToHash("0xac7a3699988146912f9166691bdff07bcfeab5c1772b38d01f2379f38f9eae6f"), topic: 1, tickID: true},
	{event: "OutputOwedUpdated", topic0: common.HexToHash("0xf86e391df3a663b688d609739c387bbbb6ee22aa5df83c2cfd7370502324f555"), topic: 1, tickID: true},
}

// tickTopics are the topics of the tick-naming events, each once.
func tickTopics() []common.Hash {
	var out []common.Hash
	for _, s := range tickSources {
		if !slices.Contains(out, s.topic0) {
			out = append(out, s.topic0)
		}
	}
	return out
}

// tickOfLog are the ticks a tick-naming log names.
func tickOfLog(l *types.Log) ([]int32, error) {
	var ticks []int32
	for _, s := range tickSources {
		if len(l.Topics) == 0 || s.topic0 != l.Topics[0] {
			continue
		}
		var w uint256.Int
		switch {
		case s.topic > 0 && s.topic < len(l.Topics):
			w.SetBytes32(l.Topics[s.topic][:])
		case s.topic == 0 && len(l.Data) >= 32*(s.word+1):
			w.SetBytes32(l.Data[32*s.word:])
		default:
			return nil, fmt.Errorf("%s log with %d topics and %d data bytes", s.event, len(l.Topics), len(l.Data))
		}
		if s.tickID {
			w.Rsh(&w, 232)
		}
		ticks = append(ticks, int32(uint32(w.Uint64())<<8)>>8)
	}
	return ticks, nil
}

// tickWalk is what a read knows of the ticks: the candidates for limit orders, and from the words read so far, the ticks
// set in each side's two bitmaps.
type tickWalk struct {
	cands       []int32
	exec, loans [2][]int32
}

// ticks are the limit-order ticks known so far, and those ones with the ticks sharing their version words.
func (t *tickWalk) ticks() (ticks, shared []int32) {
	ticks = union(t.cands, t.exec[0], t.exec[1])
	for _, tick := range ticks {
		shared = append(shared, tick, tick^1)
	}
	return ticks, union(shared)
}

// slots are the slots to read next: the bitmap words below the ones read, and for every tick known, its cell's idle
// word and its version word, then, once it is read, its buckets or its loans at the version they are at.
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
			if w.has(&versions) {
				lent, _ := leg(w.word(&versions), tick, true)
				dead, _ := leg(w.word(&versions), tick, false)
				span(execBucketSlot(side, true, tick, lent), bucketWords)
				span(execBucketSlot(side, false, tick, dead), bucketWords)
			}
		}
		for _, tick := range t.loans[side] {
			version := tickVersionSlot(side, tick)
			span(version, 1)
			if w.has(&version) {
				span(tickDataSlot(side, tick, w.word(&version).Uint64()), tickDataWords)
			}
		}
	}
	slices.SortFunc(out, func(a, b uint256.Int) int { return a.Cmp(&b) })
	return slices.DeleteFunc(slices.Compact(out), func(s uint256.Int) bool { return w.has(&s) })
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

// assemble builds the grids and the cells from the words read (every slot slots named is read), ascending by tick.
func (t *tickWalk) assemble(w *words, st *unipoolv3.State) error {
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
			if (e == unipoolv3.ExecTick{Tick: tick}) {
				continue
			}
			if !slices.Contains(ticks, tick) {
				return fmt.Errorf("%w: tick %d of token%d", ErrIncomplete, tick, side)
			}
			st.Exec[side].Ticks = append(st.Exec[side].Ticks, e)
		}
		for _, tick := range t.loans[side] {
			version := tickVersionSlot(side, tick)
			l := unipoolv3.LoanTick{Tick: tick}
			decodeTickData(from(tickDataSlot(side, tick, w.word(&version).Uint64())), &l.Data)
			st.Loans[side] = append(st.Loans[side], l)
		}
	}
	return nil
}

// heldTicks are the limit-order and cell ticks a state holds.
func heldTicks(st *unipoolv3.State) (ticks []int32) {
	for side := range 2 {
		for _, t := range st.Exec[side].Ticks {
			ticks = append(ticks, t.Tick)
		}
	}
	for _, c := range st.Cells {
		ticks = append(ticks, c.Tick)
	}
	return ticks
}

// union is every tick of lists, ascending, each once.
func union(lists ...[]int32) []int32 {
	out := slices.Concat(lists...)
	slices.Sort(out)
	return slices.Compact(out)
}
