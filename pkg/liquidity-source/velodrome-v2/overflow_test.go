package velodromev2

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The pool's checked amountIn*reserveOut reverts on a huge input; the unchecked product wrapped to a quote.
func TestCalcAmtOut_HugeVolatileInputErrors(t *testing.T) {
	t.Parallel()
	sim, err := NewPoolSimulator(entity.Pool{
		Reserves:    []string{"1000000000000000000000000", "1000000000000000000000000"},
		Tokens:      []*entity.PoolToken{{Address: "a", Decimals: 18}, {Address: "b", Decimals: 18}},
		Extra:       `{"fee":30}`,
		StaticExtra: `{"feePrecision":10000,"decimal0":"1000000000000000000","decimal1":"1000000000000000000"}`,
	})
	require.NoError(t, err)
	amountIn := new(uint256.Int).Lsh(uint256.NewInt(1), 200)
	_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: "a", Amount: *amountIn}, TokenOut: "b"})
	assert.ErrorIs(t, err, ErrInvalidAmountIn)
}
