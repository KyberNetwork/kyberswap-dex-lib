// Ported from lunarbase-v2-math 0.1.0, Copyright (c) 2026 LunarBase.
// SPDX-License-Identifier: MIT

package lunarbasev2

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// In storage v5, quotePairs and activeAssetCount are both at offset 2
// in their respective ERC-7201 namespaces.
func mappingSlot(namespace string, key [32]byte) common.Hash {
	var inner uint256.Int
	inner.SetBytes(crypto.Keccak256([]byte(namespace)))
	inner.SubUint64(&inner, 1)
	padded := inner.Bytes32()
	root := crypto.Keccak256(padded[:])
	root[31] = 2
	return crypto.Keccak256Hash(key[:], root)
}

func decodeOracle(word uint256.Int, id uint64, exponent int16, delay uint8) (Oracle, error) {
	bits := func(offset, width uint) uint64 {
		var x uint256.Int
		return x.Rsh(&word, offset).Uint64() & ((1 << width) - 1)
	}
	offset := 40 + 108*uint(id&1)
	var price uint256.Int
	if raw := bits(offset, 40); raw != 0 {
		if exponent < -12 || exponent > 33 {
			return Oracle{}, errDomain
		}
		price.SetUint64(raw)
		if exponent < 0 {
			div := big256.TenPow(int(-exponent))
			if raw%div.Uint64() != 0 {
				return Oracle{}, errDomain
			}
			price.Div(&price, div)
		} else {
			price.Mul(&price, big256.TenPow(int(exponent)))
		}
		if price.BitLen() > 112 {
			return Oracle{}, errDomain
		}
	}
	last, age := bits(0, 40), bits(offset+100, 8)
	var expiry uint64
	if last != 0 && age != 255 && last+uint64(delay) >= age {
		expiry = last + uint64(delay) - age
	}
	// Round to nearest PPM. Cancelling 10^16 from the SDK's scale and
	// denominator keeps the intermediate below 2^46.
	retreat := func(shift uint) uint32 {
		scaled := bits(offset+shift, 8) * 100 << bits(offset+79, 5)
		return uint32((scaled + (1 << 24)) >> 25)
	}
	return Oracle{Price: price, ValidThroughBlock: expiry, BidRetreatPpm: retreat(84), AskRetreatPpm: retreat(92)}, nil
}
