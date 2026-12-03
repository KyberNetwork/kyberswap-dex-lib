package fixedpoint

import (
	"errors"
	"math/big"
	"math/rand/v2"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// Solidity 0.8's checked operators have no library to call: their reference is the language's definition (the
// exact result when it fits the type, else Panic(0x11); a zero divisor Panic(0x12); int256 division truncates
// toward zero). This test holds the port to that definition on math/big, over every edge of both types and random
// operands of every width. The curve's unit vectors exercise the same operators inside the deployed functions.

var (
	two256  = new(big.Int).Lsh(big.NewInt(1), 256)
	two255  = new(big.Int).Lsh(big.NewInt(1), 255)
	maxU    = new(big.Int).Sub(two256, big.NewInt(1))
	maxS    = new(big.Int).Sub(two255, big.NewInt(1))
	minS    = new(big.Int).Neg(two255)
	panic11 = revert.Panic(revert.PanicOverflow)
	panic12 = revert.Panic(revert.PanicDivByZero)
)

func toWord(v *big.Int) *uint256.Int {
	x := new(big.Int).Set(v)
	if x.Sign() < 0 {
		x.Add(x, two256)
	}
	w, overflow := uint256.FromBig(x)
	if overflow {
		panic("operand past 256 bits")
	}
	return w
}

func fromSigned(w *uint256.Int) *big.Int {
	b := w.ToBig()
	if b.Cmp(two255) >= 0 {
		b.Sub(b, two256)
	}
	return b
}

// operands are the edge values of both types plus random words of every width, both signs.
func operands(r *rand.Rand) []*big.Int {
	out := []*big.Int{big.NewInt(0), big.NewInt(1), big.NewInt(2), big.NewInt(-1), big.NewInt(-2), maxU, new(big.Int).Sub(maxU, big.NewInt(1)),
		maxS, minS, new(big.Int).Add(minS, big.NewInt(1)), two255, new(big.Int).Lsh(big.NewInt(1), 128), new(big.Int).Lsh(big.NewInt(1), 127)}
	for bits := 1; bits <= 256; bits += 9 {
		v := new(big.Int)
		for i := 0; i < 4; i++ {
			v.Lsh(v, 64).Or(v, new(big.Int).SetUint64(r.Uint64()))
		}
		v.Rsh(v, uint(256-bits))
		out = append(out, v, new(big.Int).Neg(v))
	}
	return out
}

// call runs f and returns its result word or its revert.
func call(f func() uint256.Int) (w uint256.Int, err error) {
	defer revert.Recover(&err)
	return f(), nil
}

func expect(t *testing.T, op string, a, b *big.Int, got uint256.Int, err error, want *big.Int, wantErr *revert.Error, signedResult bool) {
	t.Helper()
	if wantErr != nil {
		if !errors.Is(err, wantErr) {
			t.Fatalf("%s(%s, %s): want %v, got %v %v", op, a, b, wantErr, got.Dec(), err)
		}
		return
	}
	if err != nil {
		t.Fatalf("%s(%s, %s): want %s, got %v", op, a, b, want, err)
	}
	g := got.ToBig()
	if signedResult {
		g = fromSigned(&got)
	}
	if g.Cmp(want) != 0 {
		t.Fatalf("%s(%s, %s): want %s, got %s", op, a, b, want, g)
	}
}

func TestCheckedUnsigned(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 12))
	var ops []*big.Int
	for _, v := range operands(r) {
		if v.Sign() >= 0 {
			ops = append(ops, v)
		}
	}
	for _, a := range ops {
		for _, b := range ops {
			x, y := toWord(a), toWord(b)
			sum := new(big.Int).Add(a, b)
			got, err := call(func() uint256.Int { return Add(x, y) })
			expect(t, "Add", a, b, got, err, sum, map[bool]*revert.Error{true: panic11}[sum.Cmp(maxU) > 0], false)
			diff := new(big.Int).Sub(a, b)
			got, err = call(func() uint256.Int { return Sub(x, y) })
			expect(t, "Sub", a, b, got, err, diff, map[bool]*revert.Error{true: panic11}[diff.Sign() < 0], false)
			prod := new(big.Int).Mul(a, b)
			got, err = call(func() uint256.Int { return Mul(x, y) })
			expect(t, "Mul", a, b, got, err, prod, map[bool]*revert.Error{true: panic11}[prod.Cmp(maxU) > 0], false)
			var q, m *big.Int
			var dz *revert.Error
			if b.Sign() == 0 {
				dz = panic12
			} else {
				q, m = new(big.Int).Quo(a, b), new(big.Int).Rem(a, b)
			}
			got, err = call(func() uint256.Int { return Div(x, y) })
			expect(t, "Div", a, b, got, err, q, dz, false)
			got, err = call(func() uint256.Int { return Mod(x, y) })
			expect(t, "Mod", a, b, got, err, m, dz, false)
			if b.IsUint64() {
				got, err = call(func() uint256.Int { return AddU(x, b.Uint64()) })
				expect(t, "AddU", a, b, got, err, sum, map[bool]*revert.Error{true: panic11}[sum.Cmp(maxU) > 0], false)
				got, err = call(func() uint256.Int { return SubU(x, b.Uint64()) })
				expect(t, "SubU", a, b, got, err, diff, map[bool]*revert.Error{true: panic11}[diff.Sign() < 0], false)
				got, err = call(func() uint256.Int { return MulU(x, b.Uint64()) })
				expect(t, "MulU", a, b, got, err, prod, map[bool]*revert.Error{true: panic11}[prod.Cmp(maxU) > 0], false)
				got, err = call(func() uint256.Int { return DivU(x, b.Uint64()) })
				expect(t, "DivU", a, b, got, err, q, dz, false)
			}
			hi, lo := FullMul(x, y)
			full := new(big.Int).Add(new(big.Int).Lsh(hi.ToBig(), 256), lo.ToBig())
			if full.Cmp(prod) != 0 {
				t.Fatalf("FullMul(%s, %s) = %s, want %s", a, b, full, prod)
			}
		}
	}
}

func TestCheckedSigned(t *testing.T) {
	r := rand.New(rand.NewPCG(13, 14))
	var ops []*big.Int
	for _, v := range operands(r) {
		if v.Cmp(maxS) <= 0 && v.Cmp(minS) >= 0 {
			ops = append(ops, v)
		}
	}
	outside := func(v *big.Int) *revert.Error {
		if v.Cmp(maxS) > 0 || v.Cmp(minS) < 0 {
			return panic11
		}
		return nil
	}
	for _, a := range ops {
		x := toWord(a)
		neg := new(big.Int).Neg(a)
		got, err := call(func() uint256.Int { return Neg(x) })
		expect(t, "Neg", a, a, got, err, neg, outside(neg), true)
		for _, b := range ops {
			y := toWord(b)
			sum := new(big.Int).Add(a, b)
			got, err := call(func() uint256.Int { return SAdd(x, y) })
			expect(t, "SAdd", a, b, got, err, sum, outside(sum), true)
			diff := new(big.Int).Sub(a, b)
			got, err = call(func() uint256.Int { return SSub(x, y) })
			expect(t, "SSub", a, b, got, err, diff, outside(diff), true)
			prod := new(big.Int).Mul(a, b)
			got, err = call(func() uint256.Int { return SMul(x, y) })
			expect(t, "SMul", a, b, got, err, prod, outside(prod), true)
			if b.Sign() == 0 {
				got, err = call(func() uint256.Int { return SDiv(x, y) })
				expect(t, "SDiv", a, b, got, err, nil, panic12, true)
				raw := SDivRaw(x, y)
				if !raw.IsZero() {
					t.Fatalf("SDivRaw(%s, 0) = %s, want 0 (EVM sdiv)", a, raw.Dec())
				}
				continue
			}
			q := new(big.Int).Quo(a, b) // truncates toward zero, as int256 `/` does
			got, err = call(func() uint256.Int { return SDiv(x, y) })
			expect(t, "SDiv", a, b, got, err, q, outside(q), true)
			if outside(q) == nil {
				raw := SDivRaw(x, y)
				if fromSigned(&raw).Cmp(q) != 0 {
					t.Fatalf("SDivRaw(%s, %s) = %s, want %s", a, b, fromSigned(&raw), q)
				}
			}
			if SLt(x, y) != (a.Cmp(b) < 0) {
				t.Fatalf("SLt(%s, %s) wrong", a, b)
			}
		}
	}
	// the EVM's sdiv wraps min / -1 to min (no panic outside checked code)
	raw := SDivRaw(toWord(minS), toWord(big.NewInt(-1)))
	if fromSigned(&raw).Cmp(minS) != 0 {
		t.Fatalf("SDivRaw(min, -1) = %s, want min", fromSigned(&raw))
	}
}
