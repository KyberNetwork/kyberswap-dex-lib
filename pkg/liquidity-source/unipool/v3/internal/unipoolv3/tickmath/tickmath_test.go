package tickmath

import (
	"testing"

	"github.com/holiman/uint256"
)

// TestBitmapIndexIsInvertedAndTickFromIndexInvertsIt holds the two index maps to their NatSpec on every int24: BitmapIndex is strictly decreasing on [−8 355 840, 8 388 607] and below 2^24,
// TickFromIndex(BitmapIndex(t)) == t for every int24 t, and TickFromIndex reads only the index's low 24 bits.
// A check of the port against its source's statements, not against the chain (the unit files are that).
func TestBitmapIndexIsInvertedAndTickFromIndexInvertsIt(t *testing.T) {
	t.Parallel()
	prev := uint64(1 << 24)
	for tick := int32(int24Min); tick <= int24Max; tick++ {
		idx := BitmapIndex(tick)
		if idx >= 1<<24 {
			t.Fatalf("BitmapIndex(%d) = %#x, past 24 bits", tick, idx)
		}
		if back := TickFromIndex(idx); back != tick {
			t.Fatalf("TickFromIndex(BitmapIndex(%d)) = %d", tick, back)
		}
		if back := TickFromIndex(idx | 0xabcdef<<24); back != tick {
			t.Fatalf("TickFromIndex reads past 24 bits at tick %d", tick)
		}
		if tick >= -8_355_840 {
			if idx >= prev {
				t.Fatalf("BitmapIndex not strictly decreasing at %d: %#x after %#x", tick, idx, prev)
			}
			prev = idx
		}
	}
	if BitmapIndex(0) != 0x807fff || BitmapIndex(-32768) != 0x80ffff || BitmapIndex(32767) != 0x800000 {
		t.Fatal("int16 ticks are not in HOME (0x80)")
	}
}

// TestTickIDLayout holds TickID to `or(shl(232, tick), version)` on its corners: the tick's 24-bit two's complement
// on top, the version untouched below.
func TestTickIDLayout(t *testing.T) {
	t.Parallel()
	v := uint256.MustFromHex("0xabcdef0123456789abcdef0123456789abcdef0123456789abcdef0123")
	for _, c := range []struct {
		tick int32
		top  uint64
	}{{0, 0}, {1, 1}, {-1, 0xffffff}, {int24Min, 0x800000}, {int24Max, 0x7fffff}, {-49, 0xffffcf}} {
		id := TickID(c.tick, v)
		var top, low, mask uint256.Int
		top.Rsh(&id, 232)
		mask.Lsh(uint256.NewInt(1), 232)
		mask.SubUint64(&mask, 1)
		low.And(&id, &mask)
		if top.Uint64() != c.top || !low.Eq(v) {
			t.Errorf("TickID(%d) = %s", c.tick, id.Hex())
		}
	}
}
