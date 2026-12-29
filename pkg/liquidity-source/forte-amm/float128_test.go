package forteamm

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// Constants copied from ALTBCEquations.sol: FLOAT_2 and FLOAT_1 must be what toPackedFloat produces.
func TestFloatConstants(t *testing.T) {
	require.Equal(t, uint256.MustFromHex("0x7f6c00000000000000000000000000000f0bdc21abb48db201e86d4000000000"), &float2)
	require.Equal(t, uint256.MustFromHex("0x7f6c00000000000000000000000000000785ee10d5da46d900f436a000000000"), &float1)
	two, err := toFloat(uint256.NewInt(2), 0)
	require.NoError(t, err)
	require.Equal(t, float2, two)
}

// sqrt512 must be the exact floor square root, since the chain's result feeds every buy quote.
func TestSqrt512(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 2000; i++ {
		var a, b uint256.Int
		a.SetBytes(big.NewInt(r.Int63()).Bytes())
		a.Mul(&a, uint256.NewInt(r.Uint64()|1)).Lsh(&a, uint(r.Intn(180)))
		b.SetUint64(r.Uint64() >> uint(r.Intn(60)))
		b.Mul(&b, &pow10Table[1+r.Intn(70)])
		hi, lo := mul512(&a, &b)
		full := new(big.Int).Lsh(hi.ToBig(), 256)
		full.Add(full, lo.ToBig())
		want := new(big.Int).Sqrt(full)
		got := sqrt512(&lo, &hi)
		require.Equal(t, want.String(), got.ToBig().String())
	}
}

func TestFloatArithmetic(t *testing.T) {
	f := func(m uint64, e int64) uint256.Int {
		v, err := toFloat(uint256.NewInt(m), e)
		require.NoError(t, err)
		return v
	}
	a, b := f(15, -1), f(25, -1) // 1.5 and 2.5
	sum, _ := fAdd(&a, &b)
	d, _ := toDecimals(&sum, 18)
	require.Equal(t, "4000000000000000000", d.Dec())
	diff, _ := fSub(&b, &a)
	d, _ = toDecimals(&diff, 18)
	require.Equal(t, "1000000000000000000", d.Dec())
	prod, _ := fMul(&a, &b)
	d, _ = toDecimals(&prod, 18)
	require.Equal(t, "3750000000000000000", d.Dec())
	q, _ := fDiv(&a, &b)
	d, _ = toDecimals(&q, 18)
	require.Equal(t, "600000000000000000", d.Dec())
	nine := f(9, 0)
	s, _ := fSqrt(&nine)
	d, _ = toDecimals(&s, 18)
	require.Equal(t, "3000000000000000000", d.Dec())
	neg, _ := fSub(&a, &b)
	_, err := toDecimals(&neg, 18)
	require.Error(t, err, "negative results revert on toUint256")
}
