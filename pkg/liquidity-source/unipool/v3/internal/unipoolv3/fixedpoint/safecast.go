package fixedpoint

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// solady 0.1.17 SafeCastLib: a narrowing cast that does not fit reverts with Overflow().

// ToUint128 is SafeCastLib.toUint128: x itself when below 2^128, else Overflow().
func ToUint128(x *uint256.Int) uint256.Int {
	if x[2] != 0 || x[3] != 0 {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	return *x
}

// ToUint64 is SafeCastLib.toUint64.
func ToUint64(x *uint256.Int) uint64 {
	if !x.IsUint64() {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	return x[0]
}

// ToUint40 is SafeCastLib.toUint40.
func ToUint40(x *uint256.Int) uint64 {
	if !x.IsUint64() || x[0] >= 1<<40 {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	return x[0]
}

// ToUint24 is SafeCastLib.toUint24.
func ToUint24(x *uint256.Int) uint32 {
	if !x.IsUint64() || x[0] >= 1<<24 {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	return uint32(x[0])
}

// ToUint16 is SafeCastLib.toUint16.
func ToUint16(x *uint256.Int) uint16 {
	if !x.IsUint64() || x[0] >= 1<<16 {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	return uint16(x[0])
}

// ToInt256 is SafeCastLib.toInt256(uint256): x itself when below 2^255, else Overflow().
func ToInt256(x *uint256.Int) uint256.Int {
	if isNeg(x) {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	return *x
}

// ToUint256 is SafeCastLib.toUint256(int256): x itself when non-negative, else Overflow().
func ToUint256(x *uint256.Int) uint256.Int {
	if isNeg(x) {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	return *x
}

// ToInt128 is SafeCastLib.toInt128(int256): x itself when in [−2^127, 2^127), else
// Overflow(). The result stays a sign-extended int256 word.
func ToInt128(x *uint256.Int) uint256.Int {
	// ((1 << 127) + uint256(x)) >> 128 == 0, unchecked
	var t uint256.Int
	t.SetUint64(1)
	t.Lsh(&t, 127)
	t.Add(&t, x)
	if t[2] != 0 || t[3] != 0 {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	return *x
}
