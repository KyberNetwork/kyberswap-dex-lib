package helper

import (
	"math/bits"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	ZX = "0x"
)

func newBitMask(start uint, end uint) *uint256.Int {
	return rangeMask(start, end)
}

func getBit(n *uint256.Int, pos uint) uint {
	return uint(new(uint256.Int).Rsh(n, pos).Uint64() & 1)
}

func setBit(n *uint256.Int, pos, val uint) {
	var bit uint256.Int
	bit.Lsh(big256.U1, pos)
	if val == 0 {
		n.And(n, bit.Not(&bit))
	} else {
		n.Or(n, &bit)
	}
}

func setMask(n *uint256.Int, mask *uint256.Int, value *uint256.Int) {
	var tmp uint256.Int
	// Clear bits in range.
	n.And(n, tmp.Not(mask))

	// Shift value to correct position and ensure value fits in mask.
	shift := uint(0)
	for _, limb := range mask {
		if limb != 0 {
			shift += uint(bits.TrailingZeros64(limb))
			break
		}
		shift += 64
	}
	tmp.Lsh(value, shift)
	tmp.And(&tmp, mask)

	// Set the bits in range.
	n.Or(n, &tmp)
}

func getMask(n *uint256.Int, start, end uint) *uint256.Int {
	result := rangeMask(start, end)
	result.And(n, result)
	return result.Rsh(result, start)
}
