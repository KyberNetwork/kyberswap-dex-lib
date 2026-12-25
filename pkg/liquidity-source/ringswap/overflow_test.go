package ringswap

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The pair reverts above uint112; unchecked math used to wrap and still quote such an input.
func TestCalcAmtOut_HugeInputErrors(t *testing.T) {
	t.Parallel()
	sim, err := NewPoolSimulator(entity.Pool{
		Reserves:    []string{"1000000000000000000000000", "1000000000000"},
		Tokens:      []*entity.PoolToken{{Address: "wa"}, {Address: "wb"}, {Address: "a"}, {Address: "b"}},
		Extra:       `{}`,
		StaticExtra: `{"fee":3,"feePrecision":1000}`,
	})
	require.NoError(t, err)

	amountIn := new(uint256.Int).Lsh(uint256.NewInt(1), 150)
	_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: "a", Amount: *amountIn},
		TokenOut:      "wb",
	})
	assert.ErrorIs(t, err, uniswapv2.ErrUint112Overflow)
}
