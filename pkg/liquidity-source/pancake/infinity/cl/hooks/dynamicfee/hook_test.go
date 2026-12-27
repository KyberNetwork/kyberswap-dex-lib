package dynamicfee_test

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/cl"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/cl/hooks/dynamicfee"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// bsc pool 0x8dcb4178 at block 141709428.
const poolJSON = `{"address":"0x8dcb41785bffa9567b42ee6b978bc6092883da0201544ea38817048ab42dd221","swapFee":800,"exchange":"pancake-infinity-cl-dynamic","type":"pancake-infinity-cl","timestamp":1798308971,"reserves":["12041395783651138","13507820570107583341130678272"],"tokens":[{"address":"0xbb4cdb9cbd36b01bd1cbaebf2de08d9173bc095c","decimals":18,"swappable":true},{"address":"0x74836cc0e821a6be18e407e6388e430b689c66e9","decimals":18,"swappable":true}],"extra":"{\"liquidity\":19099371354604283750449262,\"sqrtPriceX96\":81653035328765814335680264695585561,\"tickSpacing\":1,\"tick\":276927,\"ticks\":[{\"index\":-97046,\"liquidityGross\":3136394885177363695805,\"liquidityNet\":3136394885177363695805},{\"index\":263807,\"liquidityGross\":68276865075712694587868,\"liquidityNet\":68276865075712694587868},{\"index\":263817,\"liquidityGross\":68276865075712694587868,\"liquidityNet\":-68276865075712694587868},{\"index\":264092,\"liquidityGross\":1822031163292641357785520,\"liquidityNet\":1822031163292641357785520},{\"index\":264102,\"liquidityGross\":1822031163292641357785520,\"liquidityNet\":-1822031163292641357785520},{\"index\":268894,\"liquidityGross\":5998761099184927568359841,\"liquidityNet\":5998761099184927568359841},{\"index\":268914,\"liquidityGross\":5998761099184927568359841,\"liquidityNet\":-5998761099184927568359841},{\"index\":269219,\"liquidityGross\":3136394885177363695805,\"liquidityNet\":-3136394885177363695805},{\"index\":270767,\"liquidityGross\":1753590660260791798391944,\"liquidityNet\":1753590660260791798391944},{\"index\":270867,\"liquidityGross\":1753590660260791798391944,\"liquidityNet\":-1753590660260791798391944},{\"index\":276927,\"liquidityGross\":19099371354604283750449262,\"liquidityNet\":19099371354604283750449262},{\"index\":276940,\"liquidityGross\":19099371354604283750449262,\"liquidityNet\":-19099371354604283750449262}],\"lensBlock\":141709428,\"sB\":141709428,\"hX\":{\"m\":250000,\"b\":500,\"v\":\"3015077285797021\",\"pv\":\"3202477121920404812888671544\",\"w\":\"361405188554857975999843095606693218495369047093078\"},\"pF\":8389837100}","staticExtra":"{\"hsp\":true,\"0x0\":[true,false],\"fee\":8388608,\"params\":\"0x00000000000000000000000000000000000000000000000000000000000100c2\",\"tS\":1,\"pm\":\"0xa0ffb9c1ce1fe56963b0321b32e7a0302114058b\",\"hooks\":\"0x32c59d556b16db81dfc32525efb3cb257f7e493d\",\"p2\":\"0x31c2f6fcff4f8759b3bd5bf0e1084a055615c768\",\"vault\":\"0x238a358808379702088667322f80ac48bad5e6c4\",\"m3\":\"0xca11bde05977b3631167028862be2a173976ca11\"}","blockNumber":141709428}`

func newSim(t *testing.T) *cl.PoolSimulator {
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolJSON), &p))
	sim, err := cl.NewPoolSimulator(p, valueobject.ChainIDBSC)
	require.NoError(t, err)
	return sim
}

func quote(sim *cl.PoolSimulator, in, out int, amount string) (*pool.CalcAmtOutResult, error) {
	return sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: sim.GetTokens()[in], Amount: *uint256.MustFromDecimal(amount)},
		TokenOut:      sim.GetTokens()[out],
	})
}

// Expected amounts are CLQuoter's at the same block: selling token0 moves the price away from the
// hook's ewVWAP and pays a fee above the pool's base LP fee, selling token1 does not.
func TestImpactFeeMatchesQuoter(t *testing.T) {
	t.Parallel()
	sim := newSim(t)
	for _, c := range []struct {
		in          int
		amount, out string
	}{
		{0, "1000000000000000", "550085883246124788754236951"},
		{0, "10000000000000", "5503112302910438216103970"},
		{1, "1000000000000000000000000", "940734136454"},
	} {
		res, err := quote(sim, c.in, 1-c.in, c.amount)
		require.NoError(t, err)
		assert.Equal(t, c.out, res.TokenAmountOut.Amount.Dec())

		// exact-out finds an input whose own fee still covers the output
		in, err := sim.CalcAmtIn(pool.CalcAmtInParams{
			TokenAmountOut: pool.TokenAmt{Token: sim.GetTokens()[1-c.in], Amount: res.TokenAmountOut.Amount},
			TokenIn:        sim.GetTokens()[c.in],
		})
		require.NoError(t, err)
		back, err := quote(sim, c.in, 1-c.in, in.TokenAmountIn.Amount.Dec())
		require.NoError(t, err)
		assert.False(t, back.TokenAmountOut.Amount.Lt(&res.TokenAmountOut.Amount))
	}
}

// The swap moves the hook's ewVWAP, and a router may merge two legs into one swap, so only the first
// is quoted.
func TestSecondSwapRejected(t *testing.T) {
	t.Parallel()
	sim := newSim(t)
	res, err := quote(sim, 0, 1, "10000000000000")
	require.NoError(t, err)
	cloned := sim.CloneState().(*cl.PoolSimulator)
	cloned.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: sim.GetTokens()[0], Amount: *uint256.NewInt(10000000000000)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	_, err = quote(cloned, 0, 1, "10000000000000")
	assert.ErrorIs(t, err, dynamicfee.ErrSwappedOnce)
	_, err = quote(sim, 0, 1, "10000000000000")
	assert.NoError(t, err)
}
