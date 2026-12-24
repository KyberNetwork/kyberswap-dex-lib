package dexv2

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
)

func encodeFluidDexV2PoolAddress(dexId string, dexType uint32) string {
	return fmt.Sprintf("%s_%d", dexId, dexType)
}

func parseFluidDexV2PoolAddress(address string) (string, uint32) {
	parts := strings.Split(address, "_")
	dexType, _ := strconv.ParseUint(parts[1], 10, 32)

	return parts[0], uint32(dexType)
}

func calculateMappingStorageSlot(slot uint64, key common.Address) common.Hash {
	paddedKey := common.LeftPadBytes(key.Bytes(), 32)

	paddedSlot := word(slot)

	input := append(paddedKey, paddedSlot...)

	return crypto.Keccak256Hash(input)
}

func calculateDoubleMappingStorageSlot(slot uint64, dexType uint32, dexId common.Hash) common.Hash {
	paddedSlot := word(slot)

	key1 := word(uint64(dexType))
	key2 := common.LeftPadBytes(dexId.Bytes(), 32)

	intermediateSlot := crypto.Keccak256(append(key1, paddedSlot...))
	return crypto.Keccak256Hash(append(key2, intermediateSlot...))
}

func calculateTripleMappingStorageSlot(
	slot uint64, dexType uint32, dexId common.Hash, tickIdx int,
) common.Hash {
	paddedSlot := word(slot)

	key1 := word(uint64(dexType))

	key2 := common.LeftPadBytes(dexId.Bytes(), 32)

	var tick int256.Int // two's complement, as abi.encode(int)
	key3 := (*uint256.Int)(tick.SetInt64(int64(tickIdx))).Bytes32()

	intermediateSlot1 := crypto.Keccak256(append(key1, paddedSlot...))
	intermediateSlot2 := crypto.Keccak256(append(key2, intermediateSlot1...))
	return crypto.Keccak256Hash(append(key3[:], intermediateSlot2...))
}

func word(v uint64) []byte {
	b := uint256.NewInt(v).Bytes32()
	return b[:]
}
