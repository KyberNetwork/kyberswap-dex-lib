package tracker

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// The field extractors of the generated decoders (layout_gen.go). A storage field of nb bytes at byte offset off
// (counted from the word's least significant byte, solc's storageLayout convention) is (word >> 8·off) & (2^(8·nb) − 1).

func field(w *uint256.Int, off, nb int) uint256.Int {
	var v uint256.Int
	v.Rsh(w, uint(8*off))
	if nb < 32 {
		var mask uint256.Int
		mask.Lsh(uint256.NewInt(1), uint(8*nb))
		mask.SubUint64(&mask, 1)
		v.And(&v, &mask)
	}
	return v
}

func wordUint64(w *uint256.Int, off, nb int) uint64 {
	v := field(w, off, nb)
	return v.Uint64()
}

// wordInt64 sign-extends an intN field (N ≤ 64).
func wordInt64(w *uint256.Int, off, nb int) int64 {
	u := wordUint64(w, off, nb)
	shift := uint(64 - 8*nb)
	return int64(u<<shift) >> shift
}

// bitAt reports bit i (0 = least significant) of w.
func bitAt(w *uint256.Int, i int) bool { return w[i/64]>>(uint(i)%64)&1 == 1 }

func wordUint128(w *uint256.Int, off, nb int) uint256.Int { return field(w, off, nb) }

func wordBool(w *uint256.Int, off int) bool { return wordUint64(w, off, 1) != 0 }

func wordAddress(w *uint256.Int, off int) unipoolv3.Address {
	v := field(w, off, 20)
	b := v.Bytes32()
	var a unipoolv3.Address
	copy(a[:], b[12:])
	return a
}

func wordBig(dst *uint256.Int, w *uint256.Int, off, nb int) { *dst = field(w, off, nb) }

// wordSigned stores an intN field (N > 64, frontedYield's int128) as its sign-extended two's-complement word, the
// State's encoding of a wide signed field.
func wordSigned(dst *uint256.Int, w *uint256.Int, off, nb int) {
	v := field(w, off, nb)
	dst.ExtendSign(&v, uint256.NewInt(uint64(nb-1)))
}

// unpackTickGrid is TickMath's TickGrid unpacking: lnBase bits 0-63, minTick 64-87 and maxTick 88-111 (int24,
// sign-extended), rangeSize 112-127.
func unpackTickGrid(g uint256.Int) unipoolv3.TickGrid {
	lo := g.Uint64()
	var hi uint256.Int
	hi.Rsh(&g, 64)
	h := hi.Uint64()
	sext24 := func(x uint64) int32 { return int32(int64(x<<40) >> 40) }
	return unipoolv3.TickGrid{
		LnBase:    lo,
		MinTick:   sext24(h & 0xffffff),
		MaxTick:   sext24((h >> 24) & 0xffffff),
		RangeSize: uint16(h >> 48),
	}
}
