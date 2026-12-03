//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// UniPoolPairExecVersions on an exec grid.
//
// The pair keeps execVersions[tick >> 1].legs, one word for two ticks (2k and 2k + 1, the shift flooring below zero
// too): four 64-bit legs from the low bits, the even tick's lent and non-lent sub-buckets, then the odd tick's; a leg
// is the sub-bucket's 60-bit version over its 4-bit tag. The state holds each leg as its SubBucket's Version and Tag;
// versionWord and storeVersionWord turn the two ticks' legs into the word and back.

// maxVersion is UniPoolPairExecVersions.MAX_VERSION, (1 << 60) − 1.
const maxVersion = 1<<60 - 1

// The leg layout: TAG_BITS, TAG_MASK, LEG_MASK.
const (
	tagBits = 4
	tagMask = 1<<tagBits - 1
	legMask = ^uint64(0)
)

// bump moves a sub-bucket to version + 1, untagged; reverts SafeCastLib.Overflow() at MAX_VERSION. Its Bucket then
// holds the new version's slot, which is zero: every write of a bucket keys the version its leg holds, so no slot
// above it was ever written. A caller that still writes the retired slot (Slot._close after the bump,
// UniPoolPairSweep) works on a copy taken before the bump: the state drops that slot.
//
// port of UniPoolPairExecVersions._bump.
func (g *ExecGrid) bump(tick int32, isLent bool, version uint64) {
	if version >= maxVersion {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	s := shift(tick, isLent)
	// _write(side.execVersions[tick >> 1], LEG_MASK << shift, (version + 1) << TAG_BITS << shift)
	var mask, bits uint256.Int
	mask.SetUint64(legMask)
	mask.Lsh(&mask, s)
	bits.SetUint64(version + 1)
	bits.Lsh(&bits, tagBits)
	bits.Lsh(&bits, s)
	g.write(tick>>1, &mask, &bits)
}

// setTag writes a sub-bucket's occupancy tag (an OR of the execmath.Slot* bits), its version kept. A tag past 4 bits
// reaches the version bits, as `uint256(tag) << shift` OR-ed past TAG_MASK does on chain.
//
// port of UniPoolPairExecVersions._setTag.
func (g *ExecGrid) setTag(tick int32, isLent bool, tag uint8) {
	s := shift(tick, isLent)
	var mask, bits uint256.Int
	mask.SetUint64(tagMask)
	mask.Lsh(&mask, s)
	bits.SetUint64(uint64(tag))
	bits.Lsh(&bits, s)
	g.write(tick>>1, &mask, &bits)
}

// read is a sub-bucket's current version and tag.
//
// port of UniPoolPairExecVersions._read.
func (g *ExecGrid) read(tick int32, isLent bool) (version uint64, tag uint8) {
	word := g.load(tick)
	return leg(&word, tick, isLent)
}

// load is the tick's version word execVersions[tick >> 1].legs, its pair tick's legs included.
//
// port of UniPoolPairExecVersions._load.
func (g *ExecGrid) load(tick int32) uint256.Int {
	return g.versionWord(tick >> 1)
}

// leg is a sub-bucket's version and tag in a version word: `uint256 leg = word >> _shift(tick, isLent)`, then the
// 60-bit version over the 4-bit tag.
//
// port of UniPoolPairExecVersions._leg.
func leg(word *uint256.Int, tick int32, isLent bool) (version uint64, tag uint8) {
	var l uint256.Int
	l.Rsh(word, shift(tick, isLent))
	// (uint232((leg >> TAG_BITS) & MAX_VERSION), uint8(leg & TAG_MASK)): both masks keep bits of the low word
	return (l[0] >> tagBits) & maxVersion, uint8(l[0] & tagMask)
}

// write replaces the mask bits of execVersions[key].legs with bits (`versions.legs & ~mask | bits`: bits outside
// the mask are OR-ed in, as on chain), the word's other bits kept, and stores the word back as the legs of ticks
// 2·key and 2·key + 1.
//
// port of UniPoolPairExecVersions._write.
func (g *ExecGrid) write(key int32, mask, bits *uint256.Int) {
	word := g.versionWord(key)
	var keep uint256.Int
	keep.Not(mask)
	word.And(&word, &keep)
	word.Or(&word, bits)
	g.storeVersionWord(key, &word)
}

// shift is a leg's offset in its word: 128 for an odd tick (its low bit in two's complement), plus 64 for the
// non-lent leg.
//
// port of UniPoolPairExecVersions._shift: `or(shl(7, and(tick, 1)), shl(6,
// iszero(isLent)))`.
func shift(tick int32, isLent bool) uint {
	s := uint(tick&1) << 7
	if !isLent {
		s |= 1 << 6
	}
	return s
}

// versionWord is the storage word execVersions[key].legs: the legs of ticks 2·key (bits 0-127) and 2·key + 1
// (bits 128-255), each lent then non-lent; an absent tick's legs read zero.
func (g *ExecGrid) versionWord(key int32) uint256.Int {
	var w uint256.Int
	even := key * 2
	if i, ok := g.find(even); ok {
		w[0], w[1] = legWord(&g.Ticks[i].Lent), legWord(&g.Ticks[i].Dead)
	}
	if i, ok := g.find(even + 1); ok {
		w[2], w[3] = legWord(&g.Ticks[i].Lent), legWord(&g.Ticks[i].Dead)
	}
	return w
}

// storeVersionWord writes w back as the legs of ticks 2·key and 2·key + 1. A tick absent from the grid is inserted
// when one of its legs becomes nonzero. A leg whose version changes points its sub-bucket at the new version's slot,
// zero (see bump).
func (g *ExecGrid) storeVersionWord(key int32, w *uint256.Int) {
	even := key * 2
	g.storeLegs(even, w[0], w[1])
	g.storeLegs(even+1, w[2], w[3])
}

func (g *ExecGrid) storeLegs(tick int32, lent, dead uint64) {
	i, ok := g.find(tick)
	if !ok {
		if lent == 0 && dead == 0 {
			return
		}
		g.insert(i, tick)
	}
	t := &g.Ticks[i]
	setLeg(&t.Lent, lent)
	setLeg(&t.Dead, dead)
}

// legWord is a sub-bucket's 64-bit leg: version << TAG_BITS | tag.
func legWord(sb *SubBucket) uint64 {
	return sb.Version<<tagBits | uint64(sb.Tag)
}

// setLeg stores a 64-bit leg into a sub-bucket; a new version's bucket is that version's slot, zero.
func setLeg(sb *SubBucket, l uint64) {
	version, tag := l>>tagBits, uint8(l&tagMask)
	if version != sb.Version {
		sb.Bucket = ExecBucket{}
	}
	sb.Version, sb.Tag = version, tag
}

// find is the index of tick in the grid, and whether it is there (ascending: the index it would take if not).
func (g *ExecGrid) find(tick int32) (int, bool) {
	lo, hi := 0, len(g.Ticks)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if g.Ticks[mid].Tick < tick {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, lo < len(g.Ticks) && g.Ticks[lo].Tick == tick
}

// insert puts tick, all zero, at position i of the ascending grid.
func (g *ExecGrid) insert(i int, tick int32) {
	g.Ticks = append(g.Ticks, ExecTick{})
	copy(g.Ticks[i+1:], g.Ticks[i:])
	g.Ticks[i] = ExecTick{Tick: tick}
}

// sub is the sub-bucket of tick at its current version (execTick[TickId(tick, version)] lent, execTickDead
// otherwise, with its leg), inserting the tick, all zero, when it is absent: for a caller about to write it. The
// pointer is into the grid's slice and is not valid across another insertion into the same grid.
func (g *ExecGrid) sub(tick int32, isLent bool) *SubBucket {
	i, ok := g.find(tick)
	if !ok {
		g.insert(i, tick)
	}
	if isLent {
		return &g.Ticks[i].Lent
	}
	return &g.Ticks[i].Dead
}
