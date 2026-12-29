package poe

import (
	"math/big"
	"math/rand/v2"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// Reference values below were generated from the Python `get_quote` in
// native.md (verified bit-exact against on-chain getQuote), so these Go
// tests must match them exactly, to the last wei.

func mustU(s string) *uint256.Int { return uint256.MustFromDecimal(s) }

func mustBig(s string) *big.Int {
	v, _ := new(big.Int).SetString(s, 10)
	return v
}

func TestGetQuote_XtoY_NotCapped(t *testing.T) {
	reserveX := mustU("10000000000000000000")          // 1e19
	reserveY := uint256.NewInt(20_000_000_000)         // 2e10
	price := uint256.NewInt(2_000_000_000_000_000_000) // 2e18
	fee := uint256.NewInt(3000)
	alpha := uint256.NewInt(10500)

	q, err := getQuote(reserveX, reserveY, uint256.NewInt(10_000_000_000), true, price, fee, alpha)
	require.NoError(t, err)
	require.Equal(t, uint256.NewInt(18991), q.amountOut)
	require.Equal(t, uint256.NewInt(10_000_000_000), q.actualIn)
	require.Equal(t, uint256.NewInt(0), q.feeIn)
	require.Equal(t, uint256.NewInt(58), q.feeOut)
}

func TestGetQuote_XtoY_Capped(t *testing.T) {
	reserveX := mustU("10000000000000000000")          // 1e19
	reserveY := uint256.NewInt(20_000_000_000)         // 2e10
	price := uint256.NewInt(2_000_000_000_000_000_000) // 2e18
	fee := uint256.NewInt(3000)
	alpha := uint256.NewInt(10500)

	q, err := getQuote(reserveX, reserveY, uint256.NewInt(100_000_000_000_000_000), true, price, fee, alpha)
	require.NoError(t, err)
	require.Equal(t, uint256.NewInt(19_940_000_000), q.amountOut)
	actualIn, _ := uint256.FromDecimal("10499475576837990")
	require.Equal(t, actualIn, q.actualIn)
	require.Equal(t, uint256.NewInt(0), q.feeIn)
	require.Equal(t, uint256.NewInt(60_000_000), q.feeOut)

	// partial fill: actualIn must be strictly less than the requested amount.
	require.True(t, q.actualIn.Cmp(uint256.NewInt(100_000_000_000_000_000)) < 0)
}

func TestGetQuote_YtoX_NotCapped(t *testing.T) {
	reserveX := mustU("10000000000000000000")          // 1e19
	reserveY := uint256.NewInt(20_000_000_000)         // 2e10
	price := uint256.NewInt(2_000_000_000_000_000_000) // 2e18
	fee := uint256.NewInt(3000)
	alpha := uint256.NewInt(10500)

	q, err := getQuote(reserveX, reserveY, uint256.NewInt(5_000_000_000), false, price, fee, alpha)
	require.NoError(t, err)
	require.Equal(t, uint256.NewInt(2_492_500_000_000_000), q.amountOut)
	require.Equal(t, uint256.NewInt(5_000_000_000), q.actualIn)
	require.Equal(t, uint256.NewInt(15_000_000), q.feeIn)
	require.Equal(t, uint256.NewInt(0), q.feeOut)
}

func TestGetQuote_YtoX_Capped(t *testing.T) {
	reserveX := mustU("10000000000000000000")          // 1e19
	reserveY := uint256.NewInt(20_000_000_000)         // 2e10
	price := uint256.NewInt(2_000_000_000_000_000_000) // 2e18
	fee := uint256.NewInt(3000)
	alpha := uint256.NewInt(10500)

	q, err := getQuote(reserveX, reserveY, uint256.NewInt(100_000_000_000_000), false, price, fee, alpha)
	require.NoError(t, err)
	require.Equal(t, reserveX, q.amountOut) // fully drains the real reserve of X
	require.Equal(t, uint256.NewInt(20_308_122_082_975), q.actualIn)
	require.Equal(t, uint256.NewInt(60_924_366_249), q.feeIn)
	require.Equal(t, uint256.NewInt(0), q.feeOut)

	// partial fill: actualIn must be strictly less than the requested amount.
	require.True(t, q.actualIn.Cmp(uint256.NewInt(100_000_000_000_000)) < 0)
}

func TestGetQuote_ZeroAmountIn(t *testing.T) {
	_, err := getQuote(uint256.NewInt(1), uint256.NewInt(1), uint256.NewInt(0), true, uint256.NewInt(1), uint256.NewInt(0), uint256.NewInt(20000))
	require.ErrorIs(t, err, ErrInvalidAmountIn)
}

func TestFeeInclusive(t *testing.T) {
	for amount, want := range map[uint64]uint64{1_000_000: 3000, 1_000_001: 3001} {
		got, err := feeInclusive(uint256.NewInt(amount), uint256.NewInt(3000))
		require.NoError(t, err)
		require.Equal(t, uint256.NewInt(want), got)
	}
}

func TestFeeExclusive_RoundTrip(t *testing.T) {
	// feeExclusive(net, fee) should be the fee that, added on top of net,
	// makes feeInclusive(gross, fee) recover (approximately) that same fee.
	net := uint256.NewInt(1_000_000)
	fee := uint256.NewInt(3000)

	feeOnTop, err := feeExclusive(net, fee)
	require.NoError(t, err)
	gross := new(uint256.Int).Add(net, feeOnTop)

	recovered, err := feeInclusive(gross, fee)
	require.NoError(t, err)
	require.Equal(t, feeOnTop, recovered)
}

// TestSqrtSumMatchesBig: sqrtSum must be the exact floor root of a sum that exceeds 256 bits.
func TestSqrtSumMatchesBig(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	random := func(maxBits uint) *uint256.Int {
		z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
		return z.Rsh(z, 256-1-rng.UintN(maxBits))
	}
	for range 20000 {
		// b*c is at most about 100*a*a, as alpha bounds it in liquidity.
		a, b := random(250), random(128)
		c := new(uint256.Int).Div(a, uint256.NewInt(rng.Uint64N(1000)+1))
		if b.Gt(a) {
			b = a.Clone()
		}
		sum := new(big.Int).Mul(a.ToBig(), a.ToBig())
		sum.Add(sum, new(big.Int).Mul(b.ToBig(), c.ToBig()))
		got, err := sqrtSum(a, b, c)
		if a.IsZero() {
			continue
		}
		require.NoError(t, err)
		require.Equal(t, sum.Sqrt(sum).String(), got.Dec(), "a=%s b=%s c=%s", a, b, c)
	}
}
