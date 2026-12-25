package equalizer

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The chain reverts on these inputs; unchecked math used to wrap and still quote them.
func TestCalcAmtOut_HugeInputErrors(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		static, tokenIn, tokenOut string
		bits                      uint
	}{
		{`{"stable":true}`, "a", "b", 100},
		{`{"stable":true}`, "b", "a", 201},
		{`{"stable":false}`, "b", "a", 201},
		{`{"stable":false}`, "a", "b", 250},
	} {
		sim, err := NewPoolSimulator(entity.Pool{
			Reserves:    []string{"1000000000000000000000000", "1000000000000"},
			Tokens:      []*entity.PoolToken{{Address: "a", Decimals: 18}, {Address: "b", Decimals: 6}},
			SwapFee:     0.003,
			Extra:       ``,
			StaticExtra: c.static,
		})
		require.NoError(t, err)
		amountIn := new(uint256.Int).Lsh(uint256.NewInt(1), c.bits)
		_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: c.tokenIn, Amount: *amountIn.AddUint64(amountIn, 1000000007)},
			TokenOut:      c.tokenOut,
		})
		assert.Error(t, err, "%s %s 2^%d", c.static, c.tokenIn, c.bits)
	}
}
