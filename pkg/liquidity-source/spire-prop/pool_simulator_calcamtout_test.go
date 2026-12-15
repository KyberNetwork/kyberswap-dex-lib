package spireprop

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestSpireV2RouteQuote(t *testing.T) {
	sim := simOf(t, loadFixture(t)[0].Pool, nil)
	native := pool.AsIPoolSim(sim)
	limit := swaplimit.NewInventory(valueobject.ExchangeSpireProp, native.CalcLimit())
	params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: sim.Info.Tokens[0], Amount: *uint256.NewInt(1e16)}, TokenOut: sim.Info.Tokens[1], Limit: limit}
	res, err := native.CalcAmtOut(params)
	require.NoError(t, err)
	want, err := quoteIn(sim, 0, "10000000000000000")
	require.NoError(t, err)
	require.Equal(t, want.TokenAmountOut.Amount, res.TokenAmountOut.Amount.ToBig())
	before := limit.GetLimit(sim.quoteLimitKey()).Clone()
	native.UpdateState(pool.UpdateStateParams{TokenAmountIn: params.TokenAmountIn, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo, SwapLimit: limit})
	require.True(t, limit.GetLimit(sim.quoteLimitKey()).Lt(before))
}
