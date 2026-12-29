package ambient

import (
	"math/bits"

	"github.com/holiman/uint256"
)

func CastBitmapIndex(x int8) uint8 {
	if x >= 0 {
		return uint8(x) + 128
	}
	return uint8(int16(x) + 128)
}

func UncastBitmapIndex(x uint8) int8 {
	if x < 128 {
		return int8(int16(x) - 128)
	}
	return int8(x - 128)
}

func LobbyBit(tick int32) uint8 {
	return CastBitmapIndex(LobbyKey(tick))
}

func WeldMezzTerm(mezzBase int16, termBitArg uint8) int32 {
	return (int32(mezzBase) << 8) + int32(termBitArg)
}

func WeldLobbyMezz(lobbyIdx int8, mezzBitArg uint8) int16 {
	return (int16(lobbyIdx) << 8) + int16(mezzBitArg)
}

func WeldLobbyMezzTerm(lobbyIdx int8, mezzBitArg, termBitArg uint8) int32 {
	return (int32(lobbyIdx) << 16) + (int32(mezzBitArg) << 8) + int32(termBitArg)
}

// TruncateBitmap mirrors Bitmaps.truncateBitmap, operating on a 256-bit value.
// For right=true  → (bitmap >> shift) << shift  (zeroes the low shift bits).
// For right=false → (bitmap << shift) >> shift  (zeroes the high shift bits,
//
//	which in Solidity is implicit modulo-2²⁵⁶ overflow).
func TruncateBitmap(bitmap *uint256.Int, shift uint, right bool) *uint256.Int {
	result := new(uint256.Int)
	if right {
		return result.Lsh(result.Rsh(bitmap, shift), shift)
	}
	return result.Rsh(result.Lsh(bitmap, shift), shift)
}

// IsBitSet mirrors Bitmaps.isBitSet — position 0 is LSB.
func IsBitSet(bitmap *uint256.Int, pos uint8) bool {
	return bitmap[pos/64]>>(pos%64)&1 == 1
}

func BitAfterTrunc(bitmap *uint256.Int, shift uint, right bool) (uint8, bool) {
	bm := TruncateBitmap(bitmap, shift, right)
	if bm.IsZero() {
		return 0, true
	}
	if right {
		for i, limb := range bm {
			if limb != 0 {
				return uint8(i*64 + bits.TrailingZeros64(limb)), false
			}
		}
	}
	return uint8(bm.BitLen() - 1), false
}

func TermBump(tick int32, isUpper bool) uint16 {
	bit := TermBit(tick)
	var shiftTerm uint16
	if isUpper {
		shiftTerm = 1
	}
	return uint16(bitRelate(bit, isUpper)) + shiftTerm
}

func bitRelate(bit uint8, isUpper bool) uint8 {
	if isUpper {
		return bit
	}
	return 255 - bit
}
