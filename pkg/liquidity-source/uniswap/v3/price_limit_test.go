package uniswapv3

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// A price limit stops a swap early. The result reports the unspent input, and the spent part
// alone buys the same output, to within one unit of input.
func TestPriceLimitReportsTheUnspentInput(t *testing.T) {
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolEncoded), &ep))
	sim, err := NewPoolSimulator(ep, valueobject.ChainIDEthereum)
	require.NoError(t, err)

	for in, bps := range []uint64{9990, 10010} {
		limit := new(uint256.Int).Mul(&sim.V3Pool.SqrtRatioX96, uint256.NewInt(bps))
		limit.Div(limit, uint256.NewInt(10000))
		params := testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[in], Amount: sim.Info.Reserves[in].ToBig()},
			TokenOut:      sim.Info.Tokens[1-in]}
		res, err := sim.CalcAmountOutWithPriceLimit(params, *limit)
		require.NoError(t, err)
		require.Equal(t, limit, res.SwapInfo.(SwapInfo).NextStateSqrtRatioX96)
		unspent := res.RemainingTokenAmountIn
		require.Equal(t, params.TokenAmountIn.Token, unspent.Token)
		require.Positive(t, unspent.Amount.Sign())

		spent := new(big.Int).Sub(params.TokenAmountIn.Amount, unspent.Amount)
		params.TokenAmountIn.Amount = spent
		upper, err := sim.CalcAmountOut(params)
		require.NoError(t, err)
		params.TokenAmountIn.Amount = new(big.Int).Sub(spent, big.NewInt(1))
		lower, err := sim.CalcAmountOut(params)
		require.NoError(t, err)
		require.LessOrEqual(t, res.TokenAmountOut.Amount.Cmp(upper.TokenAmountOut.Amount), 0)
		require.GreaterOrEqual(t, res.TokenAmountOut.Amount.Cmp(lower.TokenAmountOut.Amount), 0)
	}
}
