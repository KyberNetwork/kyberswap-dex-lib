package cpmm

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The curve works on balance+1, but the vault reverts when a swap takes more than the pool holds.
func TestCalcAmtOut_NeverExceedsReserve(t *testing.T) {
	t.Parallel()
	sim, err := NewPoolSimulator(entity.Pool{
		Address:     "lp",
		Reserves:    []string{"5192296858534827628430578339644164", "7774767", "1310912514297980345043"},
		Tokens:      []*entity.PoolToken{{Address: "lp"}, {Address: "a"}, {Address: "b"}},
		Extra:       `{"fee1e9":10000000,"feeMultiplier":0}`,
		StaticExtra: `{"poolTokenNumber":3,"weights":[2,1,1]}`,
	})
	require.NoError(t, err)

	_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: "lp", Amount: *uint256.NewInt(1 << 47)},
		TokenOut:      "a",
	})
	assert.ErrorIs(t, err, ErrInsufficientReserve)
}
