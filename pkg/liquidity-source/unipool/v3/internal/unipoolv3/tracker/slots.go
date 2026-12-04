package tracker

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// storageMain is UniPoolPairUtils.STORAGE_MAIN: the ERC-7201 base of
// IUniPoolPairCore.Storage, the only storage of the pair a swap reads (the emitters' prestateTracer read checks: every
// nonzero pair slot a swap touched is carried by the state, the ERC-1967 beacon slot aside).
var storageMain = uint256.MustFromHex("0x437b3950e7479785ca551c4cb45c62a70cbd1a37f13845eeab0b7f480290cd00")

// beaconSlot is ERC-1967's beacon slot, bytes32(uint256(keccak256("eip1967.proxy.beacon")) - 1), which OpenZeppelin
// 5.4's BeaconProxy writes in its constructor (the pair is one: UniPoolFactoryCreation). Informational: the
// proxy calls the beacon it holds as an immutable; the reader checks both (Config.ProxyCodehash pins the immutable).
var beaconSlot = uint256.MustFromHex("0xa3f0ad74e5423aebfd80d3ef4346578335a9a72aeaee59ff6cb3582b35133d50")

// homeRegion is UniPoolBitmap.HOME_REGION: never recorded in `top`, always searched.
const homeRegion = 0x80

// add returns base + k.
func add(base *uint256.Int, k uint64) uint256.Int {
	var s uint256.Int
	s.AddUint64(base, k)
	return s
}

// mappingSlot is keccak256(key . slot), Solidity's slot of mapping[key] for a mapping at slot.
func mappingSlot(key, slot *uint256.Int) uint256.Int {
	var buf [64]byte
	k := key.Bytes32()
	s := slot.Bytes32()
	copy(buf[:32], k[:])
	copy(buf[32:], s[:])
	var out uint256.Int
	out.SetBytes32(crypto.Keccak256(buf[:]))
	return out
}

// int24Key is an int24 mapping key as abi.encode writes it: sign-extended to 32 bytes.
func int24Key(t int32) uint256.Int {
	var k uint256.Int
	if t >= 0 {
		k.SetUint64(uint64(t))
	} else {
		k.SetUint64(uint64(-int64(t)))
		k.Neg(&k)
	}
	return k
}

// tickID is UniPoolTypes' TickId: uint24(tick) << 232 | version.
func tickID(tick int32, version uint64) uint256.Int {
	var id uint256.Int
	id.SetUint64(uint64(uint32(tick) & 0xffffff))
	id.Lsh(&id, 232)
	var v uint256.Int
	v.SetUint64(version)
	id.Or(&id, &v)
	return id
}

// tickOfIndex inverts bitmapIndex: tick = int24(0x807fff − index).
func tickOfIndex(index uint64) int32 {
	v := (0x807fff - int64(index)) & 0xffffff
	return int32(v << 40 >> 40)
}

// tokenBase is the first slot of Storage.token0 or token1.
func tokenBase(side int) uint256.Int {
	if side == 0 {
		return add(storageMain, slotToken0)
	}
	return add(storageMain, slotToken1)
}

// bitmapBase is the first slot of a side's exec (exec true) or loan (exec false) bitmap.
func bitmapBase(side int, exec bool) uint256.Int {
	b := tokenBase(side)
	if exec {
		return add(&b, tokenSlotExecBitmap)
	}
	return add(&b, tokenSlotTickBitmap)
}

// bitmapTopSlot, bitmapMidSlot and bitmapMapSlot are a bitmap's `top`, `mid[region]` and `map` word slots
// (UniPoolBitmap: `map` at the struct's own slot, its words at keccak256(word, slot)).
func bitmapTopSlot(base *uint256.Int) uint256.Int { return add(base, bitmapSlotTop) }

func bitmapMidSlot(base *uint256.Int, region uint64) uint256.Int {
	return add(base, bitmapSlotMid+region)
}

func bitmapMapSlot(base *uint256.Int, word uint64) uint256.Int {
	m := add(base, bitmapSlotMap)
	return mappingSlot(uint256.NewInt(word), &m)
}

// execVersionsSlot is execVersions[tick >> 1].legs: one word keys two ticks.
func execVersionsSlot(side int, tick int32) uint256.Int {
	b := tokenBase(side)
	m := add(&b, tokenSlotExecVersions)
	k := int24Key(tick >> 1)
	s := mappingSlot(&k, &m)
	return add(&s, versionsSlotLegs)
}

// execBucketSlot is the first slot of execTick (lent) or execTickDead (non-lent) at TickId(tick, version).
func execBucketSlot(side int, lent bool, tick int32, version uint64) uint256.Int {
	b := tokenBase(side)
	var m uint256.Int
	if lent {
		m = add(&b, tokenSlotExecTick)
	} else {
		m = add(&b, tokenSlotExecTickDead)
	}
	id := tickID(tick, version)
	return mappingSlot(&id, &m)
}

// tickVersionSlot is tickVersion[tick] (a uint232 alone in its slot).
func tickVersionSlot(side int, tick int32) uint256.Int {
	b := tokenBase(side)
	m := add(&b, tokenSlotTickVersion)
	k := int24Key(tick)
	return mappingSlot(&k, &m)
}

// tickDataSlot is the first slot of tick[TickId(tick, version)].
func tickDataSlot(side int, tick int32, version uint64) uint256.Int {
	b := tokenBase(side)
	m := add(&b, tokenSlotTick)
	id := tickID(tick, version)
	return mappingSlot(&id, &m)
}

// flipCellSlot is the first slot of flipCell[tick].
func flipCellSlot(tick int32) uint256.Int {
	m := add(storageMain, slotFlipCell)
	k := int24Key(tick)
	return mappingSlot(&k, &m)
}

// leg is UniPoolPairExecVersions._leg: the 64-bit leg at shift
// ((tick & 1) << 7) | (!isLent << 6), version in its bits 4-63, tag in bits 0-3.
func leg(word *uint256.Int, tick int32, lent bool) (version uint64, tag uint8) {
	shift := uint(tick&1) << 7
	if !lent {
		shift |= 64
	}
	var l uint256.Int
	l.Rsh(word, shift)
	x := l.Uint64()
	return (x >> 4) & (1<<60 - 1), uint8(x & 0xf)
}

// The field extractors of the generated decoders (layout_gen.go). A storage field of nb bytes at byte offset off
// (counted from the word's least significant byte, solc's storageLayout convention) is (word >> 8·off) & (2^(8·nb) −
// 1).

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

func wordUint128(w *uint256.Int, off, nb int) uint256.Int { return field(w, off, nb) }

func wordBool(w *uint256.Int, off int) bool { return wordUint64(w, off, 1) != 0 }

func wordAddress(w *uint256.Int, off int) common.Address {
	v := field(w, off, 20)
	b := v.Bytes32()
	var a common.Address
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

// scalarSlots are the slots of every scalar the state carries, and the ERC-1967 beacon slot.
func scalarSlots() []uint256.Int {
	out := []uint256.Int{*beaconSlot}
	for _, k := range pairSlots {
		out = append(out, add(storageMain, k))
	}
	for side := range 2 {
		base := tokenBase(side)
		for _, k := range tokenSlots {
			out = append(out, add(&base, k))
		}
	}
	return out
}
