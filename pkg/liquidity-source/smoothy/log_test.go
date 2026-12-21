package smoothy

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/holiman/uint256"

	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// logBig is log as it was, on big.Int: the reference the uint256 log must match.
func logBig(x *uint256.Int) (*uint256.Int, error) {
	xx := new(big.Int).Lsh(x.ToBig(), 64)
	xx.Div(xx, u256.BONE.ToBig())
	yy, err := lg2Big(xx)
	if err != nil {
		return nil, err
	}
	result := new(big.Int).Mul(yy, ln2Multiplier.ToBig())
	result.Rsh(result, 64)
	y, overflow := uint256.FromBig(result)
	if overflow {
		return nil, ErrLogXTooLarge
	}
	return y, nil
}

func lg2Big(x *big.Int) (*big.Int, error) {
	if x.Sign() <= 0 {
		return nil, ErrLg2XMustBePositive
	}

	msb := int64(0)
	xc := new(big.Int).Set(x)
	temp := new(big.Int)

	temp.SetString("10000000000000000", 16)
	if xc.Cmp(temp) >= 0 {
		xc.Rsh(xc, 64)
		msb += 64
	}

	temp.SetUint64(0x100000000)
	if xc.Cmp(temp) >= 0 {
		xc.Rsh(xc, 32)
		msb += 32
	}

	temp.SetUint64(0x10000)
	if xc.Cmp(temp) >= 0 {
		xc.Rsh(xc, 16)
		msb += 16
	}

	temp.SetUint64(0x100)
	if xc.Cmp(temp) >= 0 {
		xc.Rsh(xc, 8)
		msb += 8
	}

	temp.SetUint64(0x10)
	if xc.Cmp(temp) >= 0 {
		xc.Rsh(xc, 4)
		msb += 4
	}

	temp.SetUint64(0x4)
	if xc.Cmp(temp) >= 0 {
		xc.Rsh(xc, 2)
		msb += 2
	}

	temp.SetUint64(0x2)
	if xc.Cmp(temp) >= 0 {
		msb += 1
	}

	res := big.NewInt(msb - 64)
	res.Lsh(res, 64)

	ux := new(big.Int).Set(x)
	shiftAmount := 127 - msb
	if shiftAmount > 0 {
		ux.Lsh(ux, uint(shiftAmount))
	} else if shiftAmount < 0 {
		ux.Rsh(ux, uint(-shiftAmount))
	}

	bit := new(big.Int).SetUint64(0x8000000000000000)
	stopBit := new(big.Int).SetUint64(0x80000000000)
	val127 := big.NewInt(127)

	for bit.Cmp(stopBit) > 0 {
		ux.Mul(ux, ux)

		b := new(big.Int).Rsh(ux, 255)

		shift := new(big.Int).Add(val127, b)
		ux.Rsh(ux, uint(shift.Uint64()))

		if b.Sign() > 0 {
			temp.Mul(bit, b)
			res.Add(res, temp)
		}

		bit.Rsh(bit, 1)
	}

	return res, nil
}

// TestLogMatchesBig checks log, past its approximation's range, against the big.Int version it replaced:
// at random values across the whole range, at random values near 1.1, and at the range's ends and powers of two.
func TestLogMatchesBig(t *testing.T) {
	var p PoolSimulator
	maxX := new(uint256.Int).Lsh(u256.BONE, 63) // log's bound, excluded
	check := func(x *uint256.Int) {
		if !x.Gt(logUpperBound) || !x.Lt(maxX) {
			return
		}
		got, err := p.log(x)
		want, errWant := logBig(x)
		if err != nil || errWant != nil || !got.Eq(want) {
			t.Fatalf("log(%s) = %v, %v; want %v, %v", x.Dec(), got, err, want, errWant)
		}
	}
	rng := rand.New(rand.NewSource(1))
	span := new(uint256.Int).Sub(maxX, logUpperBound)
	for range testutil.Rounds(300_000) {
		r, _ := uint256.FromBig(new(big.Int).Rand(rng, span.ToBig()))
		check(r.Add(r, logUpperBound))
		bits := rng.Intn(span.BitLen())
		r, _ = uint256.FromBig(new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(bits+1))))
		check(r.Add(r, logUpperBound))
	}
	for d := uint64(0); d < 1000; d++ {
		check(new(uint256.Int).AddUint64(logUpperBound, d))
		check(new(uint256.Int).SubUint64(maxX, d))
	}
	for b := uint(60); b < 186; b++ { // check skips those out of range
		for _, d := range []int64{-1, 0, 1} {
			x := new(uint256.Int).Lsh(uint256.NewInt(1), b)
			if d < 0 {
				x.SubUint64(x, 1)
			} else {
				x.AddUint64(x, uint64(d))
			}
			check(x)
		}
	}
}
