package wombatstable

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// velocore__execute of the Linea pool 0x61cb3a0c for 1 token returns (99 to the gauge, -995884 from the pool):
// the user gets the difference, while the reserve loses the full amount.
func TestSwapFeeGoesToGauge(t *testing.T) {
	t.Parallel()
	const tokenIn, tokenOut = "0x7d43aabc515c356145049227cee54b608342c0ad", "0x176211869ca2b568f2a7d4ee941e073a821ee1ff"
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(`{"address":"0x61cb3a0c59825464474ebb287a3e7d2b9b59d093",
"reserves":["10512082846507249998212","2756455502"],"tokens":[{"address":"`+tokenIn+`"},{"address":"`+tokenOut+`"}],
"extra":"{\"amp\":250000000000000,\"fee1e18\":100000000000000,\"lpTokenBalances\":{\"0x176211869ca2b568f2a7d4ee941e073a821ee1ff\":340282366920938463463374607420551071772,\"0x7d43aabc515c356145049227cee54b608342c0ad\":340282366920938461420193214579628933455},\"tokenInfo\":{\"0x176211869ca2b568f2a7d4ee941e073a821ee1ff\":{\"indexPlus1\":2,\"scale\":12},\"0x7d43aabc515c356145049227cee54b608342c0ad\":{\"indexPlus1\":1,\"scale\":0}}}",
"staticExtra":"{}"}`), &p))
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)

	in := pool.TokenAmt{Token: tokenIn, Amount: *big256.New("1000000000000000000")}
	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: tokenOut})
	require.NoError(t, err)
	assert.Equal(t, "995785", res.TokenAmountOut.Amount.Dec())

	sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
	assert.Equal(t, "2755459618", sim.Info.Reserves[1].Dec())
}
