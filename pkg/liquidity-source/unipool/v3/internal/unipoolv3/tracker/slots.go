package tracker

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
)

// storageMain is the ERC-7201 base of the pair's storage (IUniPoolPairCore.Storage).
var storageMain = uint256.MustFromHex("0x437b3950e7479785ca551c4cb45c62a70cbd1a37f13845eeab0b7f480290cd00")

// beaconSlot is ERC-1967's beacon slot: the beacon the pair proxies through.
var beaconSlot = uint256.MustFromHex("0xa3f0ad74e5423aebfd80d3ef4346578335a9a72aeaee59ff6cb3582b35133d50")

// homeRegion is the region a bitmap's top word never records: it is always searched.
const homeRegion = 0x80

// scalarSlots are the slots of every scalar the state carries.
func scalarSlots() []uint256.Int {
	var out []uint256.Int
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

func add(base *uint256.Int, k uint64) uint256.Int {
	var s uint256.Int
	s.AddUint64(base, k)
	return s
}

func tokenBase(side int) uint256.Int {
	return add(storageMain, [2]uint64{slotToken0, slotToken1}[side])
}

// element is the slot of mapping[key] for a mapping at slot base + member.
func element(base *uint256.Int, member uint64, key uint256.Int) uint256.Int {
	slot := add(base, member)
	k, s := key.Bytes32(), slot.Bytes32()
	var out uint256.Int
	out.SetBytes32(crypto.Keccak256(k[:], s[:]))
	return out
}

// tickKey is a tick as a mapping's key: an int24, sign-extended.
func tickKey(tick int32) uint256.Int {
	k := *uint256.NewInt(uint64(uint32(tick) & 0xffffff))
	k.ExtendSign(&k, uint256.NewInt(2))
	return k
}

// tickID is a tick and its version as a mapping's key (UniPoolTypes' TickId).
func tickID(tick int32, version uint64) uint256.Int {
	id := *uint256.NewInt(uint64(uint32(tick) & 0xffffff))
	id.Lsh(&id, 232)
	id.AddUint64(&id, version)
	return id
}

// bitmapBase is the first slot of a side's limit-order (exec) or loan bitmap.
func bitmapBase(side int, exec bool) uint256.Int {
	base := tokenBase(side)
	if exec {
		return add(&base, tokenSlotExecBitmap)
	}
	return add(&base, tokenSlotTickBitmap)
}

// tickOfIndex is the tick of a bitmap's bit: int24(0x807fff − index).
func tickOfIndex(index uint64) int32 { return int32((0x807fff-uint32(index))<<8) >> 8 }

// indexOfTick is the bitmap bit of a tick, tickOfIndex's inverse.
func indexOfTick(tick int32) uint64 { return uint64(0x807fff - tick) }

// execVersionsSlot is the word holding the versions of a limit-order tick and of tick ^ 1.
func execVersionsSlot(side int, tick int32) uint256.Int {
	base := tokenBase(side)
	return element(&base, tokenSlotExecVersions, tickKey(tick>>1))
}

// execBucketSlot is the first slot of a limit-order tick's lent or other bucket at a version.
func execBucketSlot(side int, lent bool, tick int32, version uint64) uint256.Int {
	base := tokenBase(side)
	if lent {
		return element(&base, tokenSlotExecTick, tickID(tick, version))
	}
	return element(&base, tokenSlotExecTickDead, tickID(tick, version))
}

func tickVersionSlot(side int, tick int32) uint256.Int {
	base := tokenBase(side)
	return element(&base, tokenSlotTickVersion, tickKey(tick))
}

// tickDataSlot is the first slot of a loan tick at a version.
func tickDataSlot(side int, tick int32, version uint64) uint256.Int {
	base := tokenBase(side)
	return element(&base, tokenSlotTick, tickID(tick, version))
}

// flipCellSlot is the first slot of a tick's flip cell.
func flipCellSlot(tick int32) uint256.Int { return element(storageMain, slotFlipCell, tickKey(tick)) }

// leg is a bucket's part of its versions word: a 60-bit version over a 4-bit tag.
func leg(word *uint256.Int, tick int32, lent bool) (version uint64, tag uint8) {
	l := word[2*(tick&1)]
	if !lent {
		l = word[2*(tick&1)+1]
	}
	return l >> 4, uint8(l & 0xf)
}

// field is the nb bytes of w at byte offset off from its least significant one.
func field(w *uint256.Int, off, nb int) uint256.Int {
	var v uint256.Int
	v.Lsh(w, uint(8*(32-off-nb)))
	v.Rsh(&v, uint(8*(32-nb)))
	return v
}

func signed(w *uint256.Int, off, nb int) uint256.Int {
	v := field(w, off, nb)
	v.ExtendSign(&v, uint256.NewInt(uint64(nb-1)))
	return v
}

func integer(w *uint256.Int, off, nb int) uint64 {
	v := field(w, off, nb)
	return v.Uint64()
}

func int24(w *uint256.Int, off int) int32 { return int32(integer(w, off, 3)<<8) >> 8 }

func wordAddress(w *uint256.Int) common.Address { return w.Bytes20() }
