package libv1

import (
	"math/rand/v2"
	"testing"

	"github.com/holiman/uint256"
)

// babylonian is the DODO SafeMath.sqrt loop (contractV2 SafeMath.sol#L56).
func babylonian(x *uint256.Int) *uint256.Int {
	var z, y, tmp, two uint256.Int
	two.SetUint64(2)
	z.Div(x, &two)
	z.AddUint64(&z, 1)
	y.Set(x)
	for z.Lt(&y) {
		y.Set(&z)
		tmp.Div(x, &z)
		tmp.Add(&tmp, &z)
		z.Div(&tmp, &two)
	}
	return &y
}

func TestSafeSqrtMatchesBabylonian(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	check := func(x *uint256.Int) {
		if got, want := SafeSqrt(x), babylonian(x); !got.Eq(want) {
			t.Fatalf("x=%s got %s want %s", x, got, want)
		}
	}
	for i := uint64(0); i < 5000; i++ {
		check(uint256.NewInt(i))
	}
	var x, one uint256.Int
	one.SetOne()
	for i := 0; i < 20000; i++ {
		x.SetBytes32(func() []byte {
			b := make([]byte, 32)
			for j := range b {
				b[j] = byte(r.Uint32())
			}
			return b
		}())
		x.Rsh(&x, uint(r.IntN(256)))
		check(&x)
		var sq uint256.Int // perfect squares and their neighbours
		sq.Rsh(&x, 128)
		sq.Mul(&sq, &sq)
		check(&sq)
		check(new(uint256.Int).Add(&sq, &one))
		check(new(uint256.Int).Sub(&sq, &one))
	}
	check(new(uint256.Int).SetAllOne())
}
