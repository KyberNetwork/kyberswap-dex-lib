package brownfiv3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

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
