package metricpropamm

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// A captured WBTC/USDC pool whose legacy bins all hold zero volume: the legacy estimate divided
// the bin's price step by the bin's volume when the remaining input fit in it, so a zero input, or
// an input used up exactly before an empty bin, divided by zero. It must refuse or quote, not panic.
func TestLegacyQuoteEmptyBinsRefuse(t *testing.T) {
	const addr = "0x73ae3e68ff4ccd3659bc49e39270de22019bcc5b"
	for _, ep := range ethereumFixturePools(t) {
		if ep.Address != addr {
			continue
		}
		sim, err := NewPoolSimulator(ep)
		require.NoError(t, err)
		sim.noStaleCheck = true
		require.Nil(t, sim.extra.Bids[0].CumulativeInput, "the pool must quote with getRateLegacy")
		tokens := sim.GetTokens()
		for dir := range 2 {
			for _, amount := range equivAmounts(sim.GetReserves()[dir]) {
				param := pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tokens[dir], Amount: amount}, TokenOut: tokens[1-dir]}
				require.NotPanics(t, func() {
					res, err := sim.CloneState().CalcAmountOut(param)
					if err == nil {
						require.Positive(t, res.TokenAmountOut.Amount.Sign(), "a quote must pay out")
					}
				}, "dir %d amount %s", dir, amount)
			}
		}
		return
	}
	t.Fatalf("fixture pool %s missing", addr)
}
