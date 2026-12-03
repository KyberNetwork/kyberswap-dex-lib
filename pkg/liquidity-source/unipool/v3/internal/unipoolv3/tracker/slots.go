package tracker

import (
	"github.com/holiman/uint256"
)

// Slot is a storage slot key of the pair (a 256-bit word).
type Slot = uint256.Int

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
	h := keccak256(buf[:])
	var out uint256.Int
	out.SetBytes32(h[:])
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

// bitmapIndex is UniPoolPairUtils._calcBitmapIndex: (0x807fff − tick) mod 2^24.
func bitmapIndex(tick int32) uint64 { return uint64(0x807fff-int64(tick)) & 0xffffff }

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
