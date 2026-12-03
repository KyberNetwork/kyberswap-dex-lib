package tracker

import (
	"slices"

	"github.com/holiman/uint256"
)

// Slots are the pair's storage slots a snapshot's State carries, sorted: the pair and token scalars' slots, each
// bitmap's top, its HOME mid word and every mid and map word a populated tick's bit sits in, and for every tick and
// cell the State holds, its version word, both buckets' words at their current versions, its loan version and
// TickData words, its cell words. It is the set a completeness check compares the chain's own accounting with
// (prestateTracer: every nonzero pair slot a swap touches must be in it, the ERC-1967 beacon slot aside) and the set
// an update must re-read when a transaction writes into it.
func (s *Snapshot) Slots() []uint256.Int {
	var out []uint256.Int
	for _, k := range pairSlots {
		out = append(out, add(storageMain, k))
	}
	st := &s.State
	for side := 0; side < 2; side++ {
		tb := tokenBase(side)
		for _, k := range tokenSlots {
			out = append(out, add(&tb, k))
		}
		for kind := 0; kind < 2; kind++ {
			base := bitmapBase(side, kind == 0)
			out = append(out, bitmapTopSlot(&base), bitmapMidSlot(&base, homeRegion))
			var ticks []int32
			if kind == 0 {
				for _, t := range st.Exec[side].Ticks {
					if t.Populated {
						ticks = append(ticks, t.Tick)
					}
				}
			} else {
				for _, t := range st.Loans[side].Ticks {
					if t.Populated {
						ticks = append(ticks, t.Tick)
					}
				}
			}
			for _, t := range ticks {
				i := bitmapIndex(t)
				out = append(out, bitmapMidSlot(&base, i>>16), bitmapMapSlot(&base, i>>8))
			}
		}
		for _, t := range st.Exec[side].Ticks {
			out = append(out, execVersionsSlot(side, t.Tick))
			for _, sb := range []struct {
				lent bool
				v    uint64
			}{{true, t.Lent.Version}, {false, t.Dead.Version}} {
				b := execBucketSlot(side, sb.lent, t.Tick, sb.v)
				for k := uint64(0); k < bucketWords; k++ {
					out = append(out, add(&b, k))
				}
			}
		}
		for _, t := range st.Loans[side].Ticks {
			out = append(out, tickVersionSlot(side, t.Tick))
			d := tickDataSlot(side, t.Tick, t.Version)
			for k := uint64(0); k < tickDataWords; k++ {
				out = append(out, add(&d, k))
			}
		}
	}
	for _, c := range st.Cells {
		cs := flipCellSlot(c.Tick)
		for k := uint64(0); k < cellWords; k++ {
			out = append(out, add(&cs, k))
		}
	}
	slices.SortFunc(out, func(a, b uint256.Int) int { return a.Cmp(&b) })
	return slices.CompactFunc(out, func(a, b uint256.Int) bool { return a.Eq(&b) })
}
