package brownfi

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The amounts are those of the two on-chain swaps in TestAmountOut, quoted and applied through the simulator.
func TestPoolSimulator(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		indexIn          int
		amountIn, oPrice string
		reserves         entity.PoolReserves
		want             string
	}{
		{1, "500000000000000000", "1352423513467265103735019722083234772018",
			entity.PoolReserves{"1055599299877346666213", "1000000000000000000000"}, "125615947866181366"},
		{0, "999999999999999998", "1355831955198352353063685248472321152625",
			entity.PoolReserves{"1000000000000000000000", "844393591061170837668"}, "3978445930977858145"},
	} {
		sim, err := NewPoolSimulator(entity.Pool{
			Tokens:   []*entity.PoolToken{{Address: "a"}, {Address: "b"}},
			Reserves: tc.reserves,
			Extra: `{"fee":15,"feePrecision":10000,"kappa":"340282366920938463463374607431768211","oPrice":"` +
				tc.oPrice + `"}`,
		})
		require.NoError(t, err)

		tokens := sim.GetTokens()
		in := pool.TokenAmt{Token: tokens[tc.indexIn], Amount: *uint256.MustFromDecimal(tc.amountIn)}
		res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: tokens[1-tc.indexIn]})
		require.NoError(t, err)
		assert.Equal(t, tc.want, res.TokenAmountOut.Amount.Dec())

		cloned := sim.CloneState()
		cloned.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut})
		var wantIn, wantOut uint256.Int
		wantIn.Add(&sim.GetReserves()[tc.indexIn], &in.Amount)
		wantOut.Sub(&sim.GetReserves()[1-tc.indexIn], &res.TokenAmountOut.Amount)
		assert.Equal(t, wantIn, cloned.GetReserves()[tc.indexIn])
		assert.Equal(t, wantOut, cloned.GetReserves()[1-tc.indexIn])
		assert.Equal(t, tc.reserves[tc.indexIn], sim.GetReserves()[tc.indexIn].Dec(), "original changed")
	}
}
