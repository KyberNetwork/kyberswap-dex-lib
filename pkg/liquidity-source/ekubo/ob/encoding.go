package ekuboob

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	// YulRouterHopTypeLimitOrders is hop type 0x03 in Ekubo YulRouter v0.9.0 (@ekubo/yul-router-sdk).
	YulRouterHopTypeLimitOrders byte = 0x03

	// CoreForwardSelector is bytes4(keccak256("forward(address)")).
	coreForwardSelector0 byte = 0x10
	coreForwardSelector1 byte = 0x1e
	coreForwardSelector2 byte = 0x89
	coreForwardSelector3 byte = 0x52
)

// PackTakeParameters packs Ekubo's 32-byte TakeParameters word:
// (int128(signedAmount) << 128) | (consumeAll << 49) | (isToken1 << 48) | (uint24(startLevel) << 24) | uint24(limitLevel).
func PackTakeParameters(
	amount uint256.Int,
	isExactOut bool,
	isToken1 bool,
	startLevel int32,
	limitLevel int32,
	consumeAll bool,
) ([32]byte, error) {
	var out [32]byte
	if !IsValidLevel(startLevel) || !IsValidLevel(limitLevel) {
		return out, ErrInvalidLevel
	}
	if amount.IsZero() {
		if isExactOut {
			return out, ErrZeroAmount
		}
	} else if isExactOut {
		// Exact-out negative int128 allows magnitudes up to 2^127 (int128.min), though Core debt bounds calculated <= 2^127 - 1.
		if amount.Gt(big256.U2Pow127) {
			return out, ErrAmountOverflow
		}
	} else if amount.Gt(maxInt128) {
		return out, ErrAmountOverflow
	}

	var signed128 [16]byte
	if isExactOut && !amount.IsZero() {
		// Two's complement 128-bit negation: (~amount + 1) & ((1 << 128) - 1).
		var neg uint256.Int
		neg[0] = ^amount[0]
		neg[1] = ^amount[1]
		neg.AddUint64(&neg, 1)
		neg[2] = 0
		neg[3] = 0
		b32 := neg.Bytes32()
		copy(signed128[:], b32[16:32])
	} else {
		b32 := amount.Bytes32()
		copy(signed128[:], b32[16:32])
	}

	copy(out[0:16], signed128[:])
	var flags byte
	if isToken1 {
		flags |= 0x01
	}
	if consumeAll {
		flags |= 0x02
	}
	out[25] = flags
	encodeInt24(out[26:29], startLevel)
	encodeInt24(out[29:32], limitLevel)
	return out, nil
}

// EncodeForwardPayload builds the 96-byte payload passed after the forwardee address in Core.forward:
// abi.encode(token0, token1, takeParams).
func EncodeForwardPayload(token0, token1 common.Address, takeParams [32]byte) ([96]byte, error) {
	var payload [96]byte
	if compareAddress(token0, token1) >= 0 {
		return payload, fmt.Errorf("%w: tokens must be strictly sorted", ErrInvalidPool)
	}
	copy(payload[12:32], token0[:])
	copy(payload[44:64], token1[:])
	copy(payload[64:96], takeParams[:])
	return payload, nil
}

// EncodeCoreForwardCalldata builds the complete 132-byte calldata for Core.forward(limitOrders)
// matching LimitOrdersLib.take in Ekubo evm-contracts.
func EncodeCoreForwardCalldata(
	limitOrders, token0, token1 common.Address,
	takeParams [32]byte,
) ([]byte, error) {
	if limitOrders == (common.Address{}) {
		return nil, fmt.Errorf("%w: zero limitOrders forwardee", ErrInvalidPool)
	}
	payload, err := EncodeForwardPayload(token0, token1, takeParams)
	if err != nil {
		return nil, err
	}
	calldata := make([]byte, 132)
	calldata[0] = coreForwardSelector0
	calldata[1] = coreForwardSelector1
	calldata[2] = coreForwardSelector2
	calldata[3] = coreForwardSelector3
	copy(calldata[16:36], limitOrders[:])
	copy(calldata[36:132], payload[:])
	return calldata, nil
}

// EncodeYulRouterHop encodes SwapInfo as a 68-byte Ekubo YulRouter v0.9.0 LimitOrdersHop (hop type 0x03),
// matching @ekubo/yul-router-sdk encodeLimitOrdersHop byte for byte:
// 0x03 || forwardee (20B) || token0 (20B) || token1 (20B) || startLevel (3B) || limitLevel (3B) || flags (1B).
func EncodeYulRouterHop(info SwapInfo) ([68]byte, error) {
	var hop [68]byte
	if info.Forwardee == (common.Address{}) {
		return hop, fmt.Errorf("%w: zero forwardee", ErrInvalidPool)
	}
	if compareAddress(info.Token0, info.Token1) >= 0 {
		return hop, fmt.Errorf("%w: tokens must be strictly sorted", ErrInvalidPool)
	}
	if !IsValidLevel(info.StartLevel) || !IsValidLevel(info.LimitLevel) {
		return hop, ErrInvalidLevel
	}

	noInput := info.ConsumedAmount == nil || info.ConsumedAmount.IsZero()
	if info.AllowPartial && noInput {
		return hop, ErrZeroAmount
	}
	increasing := info.IsExactOut != info.IsToken1
	if !noInput {
		if (increasing && info.StartLevel > info.LimitLevel) || (!increasing && info.StartLevel < info.LimitLevel) {
			return hop, fmt.Errorf("%w: empty window [%d, %d]", ErrInvalidLevel, info.StartLevel, info.LimitLevel)
		}
	}

	hop[0] = YulRouterHopTypeLimitOrders
	copy(hop[1:21], info.Forwardee[:])
	copy(hop[21:41], info.Token0[:])
	copy(hop[41:61], info.Token1[:])
	encodeInt24(hop[61:64], info.StartLevel)
	encodeInt24(hop[64:67], info.LimitLevel)
	if info.AllowPartial {
		hop[67] = 0x01
	}
	return hop, nil
}

func encodeInt24(dst []byte, level int32) {
	raw := uint32(level) & 0xff_ffff
	dst[0] = byte(raw >> 16)
	dst[1] = byte(raw >> 8)
	dst[2] = byte(raw)
}
