package uniswapv4

import (
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// A fee of 100% or more leaves nothing, so no gross amount can reach net: the pool must refuse it.
func TestGrossBeforeFee_FeeTakesAll(t *testing.T) {
	t.Parallel()
	for _, feeNum := range []uint64{10_000, 10_001} {
		assert.Equal(t, big256.UMax, GrossBeforeFee(uint256.NewInt(5), uint256.NewInt(feeNum), uint256.NewInt(10_000)))
	}
}

// GrossBeforeFee must exactly invert the exact-in fee deduction: gross leaves at least net after the fee,
// and gross-1 does not.
func TestGrossBeforeFee(t *testing.T) {
	t.Parallel()
	afterFee := func(gross, feeNum, feeDenom *uint256.Int) uint64 {
		var fee uint256.Int
		fee.Div(fee.Mul(gross, feeNum), feeDenom)
		return fee.Sub(gross, &fee).Uint64()
	}
	million := uint256.NewInt(1_000_000)
	for _, fee := range [][2]*uint256.Int{
		{uint256.NewInt(0), million},
		{uint256.NewInt(6000), million},
		{uint256.NewInt(199_999), million},
		{uint256.NewInt(9_900), uint256.NewInt(10_000)},
		{uint256.NewInt(5_964_214_711_729_622), big256.BONE},
	} {
		for _, net := range []uint64{1, 2, 3, 99, 994, 1_000_000, 123_456_789_012} {
			gross := GrossBeforeFee(uint256.NewInt(net), fee[0], fee[1])
			assert.GreaterOrEqual(t, afterFee(gross, fee[0], fee[1]), net, "fee %v net %d", fee[0], net)
			assert.Less(t, afterFee(gross.SubUint64(gross, 1), fee[0], fee[1]), net,
				"fee %v net %d", fee[0], net)
		}
	}
}

// MinAmountIn is how exact-in-only hooks answer CalcIn: the result must reach amountOut and 1 wei less must not,
// wherever the search starts.
func TestMinAmountIn(t *testing.T) {
	t.Parallel()
	errTooSmall, errTooLarge := errors.New("too small"), errors.New("too large")
	minIn, maxIn := uint256.NewInt(1_000), new(uint256.Int).Lsh(big256.U1, 100)
	// out = floor(in * 3 / 7) - 5, erroring outside [minIn, maxIn] like a hook's bound checks
	calcAmountOut := func(amountIn *uint256.Int) (*uint256.Int, error) {
		if amountIn.Lt(minIn) {
			return nil, errTooSmall
		} else if amountIn.Gt(maxIn) {
			return nil, errTooLarge
		}
		out := new(uint256.Int).Mul(amountIn, uint256.NewInt(3))
		return out.SubUint64(out.Div(out, uint256.NewInt(7)), 5), nil
	}

	rng := rand.New(rand.NewPCG(1, 2))
	for range 1000 {
		amountOut := new(uint256.Int).Lsh(uint256.NewInt(1+rng.Uint64N(1e9)), uint(rng.IntN(60)))
		guess := new(uint256.Int).Lsh(uint256.NewInt(1+rng.Uint64N(1e9)), uint(rng.IntN(90)))
		amountIn, err := MinAmountIn(amountOut, guess, calcAmountOut)
		require.NoError(t, err, "amountOut %s guess %s", amountOut, guess)

		out, err := calcAmountOut(amountIn)
		require.NoError(t, err)
		require.GreaterOrEqual(t, out.Cmp(amountOut), 0, "amountIn %s gives %s < %s", amountIn, out, amountOut)
		if out, err = calcAmountOut(new(uint256.Int).SubUint64(amountIn, 1)); err == nil {
			require.Negative(t, out.Cmp(amountOut), "amountIn %s is not minimal for %s", amountIn, amountOut)
		}
	}

	// the largest reachable amountOut sits right below the end of the range
	maxOut, _ := calcAmountOut(maxIn)
	amountIn, err := MinAmountIn(maxOut, uint256.NewInt(1), calcAmountOut)
	require.NoError(t, err)
	out, _ := calcAmountOut(amountIn)
	outLess, _ := calcAmountOut(new(uint256.Int).SubUint64(amountIn, 1))
	assert.True(t, out.Cmp(maxOut) == 0 && outLess.Cmp(maxOut) < 0, "amountIn %s", amountIn)
	_, err = MinAmountIn(new(uint256.Int).AddUint64(maxOut, 1), uint256.NewInt(1), calcAmountOut)
	assert.ErrorIs(t, err, ErrAmountOutUnreachable)
	_, err = MinAmountIn(uint256.NewInt(0), nil, calcAmountOut)
	assert.ErrorIs(t, err, ErrInvalidAmountOut)
}
