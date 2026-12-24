package angstrom

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
)

const HASH_TO_STORE_KEY_SHIFT = 40

var mask24Bytes = uint256.NewInt(0xFFFFFF)
var bytes27Padding = make([]byte, 5)
var StorageSlotUnlockedFeesVariable = common.HexToHash("0x2") // _unlockedFees mapping

func keyFromAssetsUnchecked(asset0, asset1 common.Address) []byte {
	hash := crypto.Keccak256Hash(
		common.LeftPadBytes(asset0[:], 32),
		common.LeftPadBytes(asset1[:], 32),
	)

	// Bytes 5..31 of (hash << 40) with leading zero bytes dropped.
	var buf [37]byte
	z := 0
	for z < len(hash) && hash[z] == 0 {
		z++
	}
	copy(buf[:], hash[z:])
	return buf[5:32]
}

func calculateUnlockedFeeSlot(key []byte, baseSlot common.Hash) common.Hash {
	return crypto.Keccak256Hash(key[:], bytes27Padding, baseSlot[:])
}

func extractUnlockedFee(data *uint256.Int) (unlockedFee, protocolUnlockedFee *uint256.Int) {
	unlockedFee = new(uint256.Int).And(data, mask24Bytes)
	protocolUnlockedFee = new(uint256.Int).Rsh(data, 24)
	protocolUnlockedFee.And(protocolUnlockedFee, mask24Bytes)

	return
}
