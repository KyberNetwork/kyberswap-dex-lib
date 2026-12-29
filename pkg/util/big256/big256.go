package big256

import (
	"math"
	"math/big"
	"math/bits"

	"github.com/KyberNetwork/int256"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"golang.org/x/exp/constraints"
)

var (
	U2Pow4   = new(uint256.Int).Lsh(U1, 4)
	U2Pow8   = new(uint256.Int).Lsh(U1, 8)
	U2Pow16  = new(uint256.Int).Lsh(U1, 16)
	U2Pow32  = new(uint256.Int).Lsh(U1, 32)
	U2Pow34  = new(uint256.Int).Lsh(U1, 34)
	U2Pow64  = new(uint256.Int).Lsh(U1, 64)
	U2Pow66  = new(uint256.Int).Lsh(U1, 66)
	U2Pow94  = new(uint256.Int).Lsh(U1, 94)
	U2Pow95  = new(uint256.Int).Lsh(U1, 95)
	U2Pow96  = new(uint256.Int).Lsh(U1, 96)
	U2Pow98  = new(uint256.Int).Lsh(U1, 98)
	U2Pow112 = new(uint256.Int).Lsh(U1, 112)
	U2Pow127 = new(uint256.Int).Lsh(U1, 127)
	U2Pow128 = new(uint256.Int).Lsh(U1, 128)
	U2Pow160 = new(uint256.Int).Lsh(U1, 160)
	U2Pow192 = new(uint256.Int).Lsh(U1, 192)

	UMaxU34  = new(uint256.Int).SubUint64(U2Pow34, 1)
	UMaxU66  = new(uint256.Int).SubUint64(U2Pow66, 1)
	UMaxU98  = new(uint256.Int).SubUint64(U2Pow98, 1)
	UMaxU112 = new(uint256.Int).SubUint64(U2Pow112, 1)
	UMaxU128 = new(uint256.Int).SubUint64(U2Pow128, 1)
	UMax     = new(uint256.Int).SetAllOne()

	U0      = uint256.NewInt(0)
	U1      = uint256.NewInt(1)
	U2      = uint256.NewInt(2)
	U3      = uint256.NewInt(3)
	U4      = uint256.NewInt(4)
	U5      = uint256.NewInt(5)
	U6      = uint256.NewInt(6)
	U8      = uint256.NewInt(8)
	U9      = uint256.NewInt(9)
	U10     = uint256.NewInt(10)
	U99     = uint256.NewInt(99)
	U100    = uint256.NewInt(100)
	U999    = uint256.NewInt(999)
	U1000   = uint256.NewInt(1000)
	U2000   = uint256.NewInt(2000)
	U100000 = uint256.NewInt(100000)

	MinSqrtRatio    = uint256.NewInt(4295128739)
	MaxSqrtRatio, _ = NewUint256("1461446703485210103287273052203988822378723970342")

	UBasisPoint = uint256.NewInt(10000)
)

var BONE = TenPow(18)
var BoneFloat, _ = new(big.Float).SetString("1000000000000000000")

var (
	preTenPow = lo.Map(lo.Range(36+1), func(n int, _ int) *uint256.Int {
		if n < 20 {
			return uint256.NewInt(uint64(math.Pow10(n)))
		}
		tmp := uint256.NewInt(uint64(n))
		return tmp.Exp(U10, tmp)
	})
)

// TenPow returns 10^decimal. The result may be a shared precomputed value: callers must not modify it.
func TenPow[T constraints.Integer](decimal T) *uint256.Int {
	if int(decimal) < len(preTenPow) {
		return preTenPow[decimal]
	}
	tmp := uint256.NewInt(uint64(decimal))
	return tmp.Exp(U10, tmp)
}

func New0() *uint256.Int {
	return U0.Clone()
}

func New(s string) *uint256.Int {
	res, _ := uint256.FromDecimal(s)
	return res
}

func SNew(s string) *int256.Int {
	res, _ := int256.FromDec(s)
	return res
}

func NewI(i int64) *uint256.Int {
	if i >= 0 {
		return uint256.NewInt(uint64(i))
	}
	var res uint256.Int
	return res.SubUint64(&res, uint64(-i))
}

func SInt256(i *uint256.Int) *int256.Int {
	return (*int256.Int)(i).Clone()
}

func SNeg(i *uint256.Int) *int256.Int {
	return new(int256.Int).Neg((*int256.Int)(i))
}

func SFloat64(i *int256.Int) float64 {
	if i.IsPositive() {
		return ((*uint256.Int)(i)).Float64()
	}
	var tmp int256.Int
	return -(*uint256.Int)(tmp.Neg(i)).Float64()
}

func NewUint256(s string) (res *uint256.Int, err error) {
	res = new(uint256.Int)
	err = res.SetFromDecimal(s)
	return
}

func FromBig(big *big.Int) *uint256.Int {
	u, _ := uint256.FromBig(big)
	return u
}

func SFromBig(big *big.Int) *int256.Int {
	i, _ := int256.FromBig(big)
	return i
}

// ToBigBacked sets z to the unsigned u with words as its storage. Keeping z and words in one
// caller-owned struct saves big.Int's own allocations on hot result paths.
func ToBigBacked(z *big.Int, words *[4]big.Word, u *uint256.Int) *big.Int {
	if bits.UintSize != 64 {
		return z.Set(u.ToBig())
	}
	n := len(u)
	for n > 0 && u[n-1] == 0 {
		n--
	}
	for i := range n {
		words[i] = big.Word(u[i])
	}
	return z.SetBits(words[:n])
}

func ToBig(u *uint256.Int) *big.Int {
	if u.Sign() < 0 {
		n := u.Clone()
		b := n.Neg(n).ToBig()
		return b.Neg(b)
	}
	return u.ToBig()
}

func MustFromBigs[S ~[]*big.Int](bigs S) []*uint256.Int {
	return lo.Map(bigs, func(b *big.Int, _ int) *uint256.Int {
		return uint256.MustFromBig(b)
	})
}

func MustFromInt64(x int64) *uint256.Int {
	return uint256.MustFromBig(new(big.Int).SetInt64(x))
}

func Cap(n *uint256.Int, min *uint256.Int, max *uint256.Int) *uint256.Int {
	if !n.Gt(min) {
		return new(uint256.Int).Add(min, U1)
	}
	if !n.Lt(max) {
		return new(uint256.Int).Sub(max, U1)
	}
	return n
}

func CapPriceLimit(priceLimit *uint256.Int) *uint256.Int {
	if !priceLimit.Gt(MinSqrtRatio) {
		return priceLimit.AddUint64(MinSqrtRatio, 1)
	}
	if !priceLimit.Lt(MaxSqrtRatio) {
		return priceLimit.SubUint64(MaxSqrtRatio, 1)
	}
	return priceLimit
}

// Min returns the smaller of a or b.
func Min(a, b *uint256.Int) *uint256.Int {
	if a == nil || b == nil {
		return nil
	} else if a.Lt(b) {
		return a
	}
	return b
}

// Max returns the larger of a or b.
func Max(a, b *uint256.Int) *uint256.Int {
	if a == nil || b == nil {
		return nil
	} else if a.Gt(b) {
		return a
	}
	return b
}

func DivUp(x, y *uint256.Int) *uint256.Int {
	var q, rem uint256.Int
	if q.DivMod(x, y, &rem); !rem.IsZero() {
		q.AddUint64(&q, 1)
	}
	return &q
}

// MulDivUp multiplies x and y, then divides by denominator, rounding up, and stores the result in res.
func MulDivUp(res, x, y, denominator *uint256.Int) *uint256.Int {
	_ = v3Utils.MulDivRoundingUpV2(x, y, denominator, res)
	return res
}

// MulDivDown multiplies x and y, then divides by denominator, rounding down, and stores the result in res.
func MulDivDown(res, x, y, denominator *uint256.Int) *uint256.Int {
	res.MulDivOverflow(x, y, denominator)
	return res
}

func MulDiv(x, y, denominator *uint256.Int) *uint256.Int {
	var res uint256.Int
	res.MulDivOverflow(x, y, denominator)
	return &res
}

func MulDivRounding(res, x, y, denominator *uint256.Int, roundingUp bool) *uint256.Int {
	return lo.Ternary(roundingUp, MulDivUp, MulDivDown)(res, x, y, denominator)
}

// MulWadUp multiplies x and y, then divides by BONE, rounding up, and stores the result in res.
func MulWadUp(res, x, y *uint256.Int) *uint256.Int {
	return MulDivUp(res, x, y, BONE)
}

// MulWadDown multiplies x and y, then divides by BONE, rounding down, and stores the result in res.
func MulWadDown(res, x, y *uint256.Int) *uint256.Int {
	return MulDivDown(res, x, y, BONE)
}

// Mul512 returns the full 512-bit product of x*y as (hi, lo) by value.
// Uses 128-bit halving to compute hi without MulMod, avoiding the Reciprocal cost.
func Mul512(x, y *uint256.Int) (hi, lo uint256.Int) {
	lo.Mul(x, y)

	var xL, xH, yL, yH uint256.Int
	xL.And(x, UMaxU128)
	xH.Rsh(x, 128)
	yL.And(y, UMaxU128)
	yH.Rsh(y, 128)

	// cross = (xL*yL)>>128 + xH*yL + xL*yH
	// Track 256-bit overflow carries: each carry contributes 2^128 to hi.
	var cross, tmp uint256.Int
	cross.Mul(&xL, &yL)
	cross.Rsh(&cross, 128)

	tmp.Mul(&xH, &yL)
	_, c1 := cross.AddOverflow(&cross, &tmp)

	tmp.Mul(&xL, &yH)
	_, c2 := cross.AddOverflow(&cross, &tmp)

	hi.Mul(&xH, &yH)
	cross.Rsh(&cross, 128)
	hi.Add(&hi, &cross)
	if c1 {
		hi.Add(&hi, U2Pow128)
	}
	if c2 {
		hi.Add(&hi, U2Pow128)
	}
	return
}
