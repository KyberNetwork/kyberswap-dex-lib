package brownfiv3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The pair reverts above uint112, and scaling such an amount to 18 decimals used to wrap.
func TestPoolSimulator_HugeAmountErrors(t *testing.T) {
	t.Parallel()
	sim := *simWETHUSDC
	sim.Gamma = 100_000_000 // cutoff off: only the reserve limits the quote

	// (2^250 + 2^20) * 1e12 wraps to 2^20 * 1e12
	huge := new(uint256.Int).Lsh(uint256.NewInt(1), 250)
	huge.AddUint64(huge, 1<<20)
	for i := range 2 {
		in, out := sim.Info.Tokens[i], sim.Info.Tokens[1-i]
		_, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: in, Amount: *huge}, TokenOut: out})
		assert.Error(t, err, "in %s", in)
		_, err = sim.CalcAmtIn(pool.CalcAmtInParams{
			TokenAmountOut: pool.TokenAmt{Token: out, Amount: *huge}, TokenIn: in})
		assert.Error(t, err, "out %s", out)
	}
}

// BrownFiV3Pair multiplies scaled*amountOut checked and keeps balances in uint112, so both revert. With kappa = 2 the
// exact-in curve multiplies reserveOut*amountIn, which must not wrap into a lower quote.
func TestPoolSimulator_DeepDrawAndProductOverflow(t *testing.T) {
	t.Parallel()
	pow := func(bits uint) *uint256.Int { return new(uint256.Int).Lsh(uint256.NewInt(1), bits) }

	out := new(uint256.Int).SubUint64(pow(111), 1)
	_, err := getAmountInWithoutCutoff(6, 18, out, pow(111), q64, q64, q64, 3000)
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)

	sim := *simWETHUSDC
	sim.Gamma = 100_000_000
	sim.KB, sim.KQ = q64x2, q64x2
	sim.reserves = [2]*uint256.Int{pow(111), pow(60)}
	weth, usdc := sim.Info.Tokens[0], sim.Info.Tokens[1]

	_, err = sim.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: weth, Amount: *out}, TokenIn: usdc})
	assert.Error(t, err)

	quote := func(amountIn *uint256.Int) *uint256.Int {
		res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: usdc, Amount: *amountIn}, TokenOut: weth})
		require.NoError(t, err)
		return &res.TokenAmountOut.Amount
	}
	small, big := quote(pow(100)), quote(pow(108))
	assert.False(t, big.Lt(small), "%s < %s", big.Dec(), small.Dec())
}
