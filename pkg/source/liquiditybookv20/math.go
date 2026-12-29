package liquiditybookv20

import (
	"sync"
	"sync/atomic"

	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// binPrices keeps calcPriceFromID's prices by bin step and id: a bin's price depends on nothing else, and every
// quote prices each bin it crosses with a 128.128 power. Callers never write to a price (pow already returns the
// shared scale for the bin at 2^23). Prices are never removed: it stops taking new ones at maxBinPrices, about
// 4 MB at some 130 bytes a price, and computes the rest as before.
var (
	binPrices     sync.Map // uint64(binStep)<<32 | uint64(id) -> *uint256.Int
	binPriceCount atomic.Int64
)

const maxBinPrices = 1 << 15

func getPriceFromID(id uint32, binStep uint16) (*uint256.Int, error) {
	key := uint64(binStep)<<32 | uint64(id)
	if price, ok := binPrices.Load(key); ok {
		return price.(*uint256.Int), nil
	}
	price, err := calcPriceFromID(id, binStep)
	if err != nil {
		return nil, err
	}
	if binPriceCount.Load() < maxBinPrices {
		if _, loaded := binPrices.LoadOrStore(key, price); !loaded {
			binPriceCount.Add(1)
		}
	}
	return price, nil
}

func calcPriceFromID(id uint32, binStep uint16) (*uint256.Int, error) {
	var base, exponent uint256.Int
	getBase(binStep, &base)
	getExponent(id, &exponent)
	return pow(&base, &exponent)
}

func getBase(binStep uint16, base *uint256.Int) *uint256.Int {
	var u uint256.Int
	u.Lsh(u.SetUint64(uint64(binStep)), scaleOffset)
	return base.Add(scale, u.Div(&u, uBasisPointMax))
}

// getExponent writes id - 2^23 into exponent, in two's complement.
func getExponent(id uint32, exponent *uint256.Int) *uint256.Int {
	return exponent.SubUint64(exponent.SetUint64(uint64(id)), realIDShift)
}

func pow(x, y *uint256.Int) (*uint256.Int, error) {
	if y.IsZero() {
		return scale, nil
	}

	var absY, squared, tmp uint256.Int
	absY.Abs(y)
	invert := y.Sign() < 0

	result := new(uint256.Int)
	if absY.Lt(powU) {
		result.Set(scale)
		squared.Set(x)

		if x.Cmp(big256.UMaxU128) > 0 {
			squared.Div(big256.UMax, &squared)
			invert = !invert
		}

		for i := 0x1; i <= 0x80000; i <<= 1 {
			if absY[0]&uint64(i) != 0 {
				result.Rsh(tmp.Mul(result, &squared), 128)
			}
			if i < 0x80000 {
				squared.Rsh(tmp.Mul(&squared, &squared), 128)
			}
		}
	}

	if result.IsZero() {
		return nil, ErrPowUnderflow
	}

	if invert {
		result.Div(big256.UMax, tmp.Set(result))
	}

	return result, nil
}

// The helpers below write their result into z, which must not be one of their inputs.

func shiftDivRoundUp(z, x *uint256.Int, offset uint8, denominator *uint256.Int) error {
	if err := shiftDivRoundDown(z, x, offset, denominator); err != nil {
		return err
	}

	var v uint256.Int
	if !denominator.IsZero() && !v.Mod(v.Lsh(x, uint(offset)), denominator).IsZero() {
		z.AddUint64(z, 1)
	}

	return nil
}

// shiftDivRoundDown rejects a shifted x over 256 bits: the pair's 512-bit path is not ported here.
func shiftDivRoundDown(z, x *uint256.Int, offset uint8, denominator *uint256.Int) error {
	if x.BitLen()+int(offset) > 256 {
		return ErrMulDivOverflow
	}
	z.Div(z.Lsh(x, uint(offset)), denominator)
	return nil
}

func mulShiftRoundUp(z, x, y *uint256.Int, offset uint8) error {
	if err := mulShiftRoundDown(z, x, y, offset); err != nil {
		return err
	}
	var v, mask uint256.Int
	mask.SubUint64(mask.Lsh(big256.U1, uint(offset)), 1)
	if !v.And(v.Mul(x, y), &mask).IsZero() {
		z.AddUint64(z, 1)
	}
	return nil
}

// mulShiftRoundDown rejects a product over 256 bits: the pair's 512-bit path is not ported here.
func mulShiftRoundDown(z, x, y *uint256.Int, offset uint8) error {
	if _, overflow := z.MulOverflow(x, y); overflow {
		return ErrMulShiftOverflow
	}
	z.Rsh(z, uint(offset))
	return nil
}
