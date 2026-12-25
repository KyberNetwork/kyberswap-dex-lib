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

	// bytes27(hash << 40) is always hash[5:32], leading zero bytes included.
	return hash[5:32]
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
