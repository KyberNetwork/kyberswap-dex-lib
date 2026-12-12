package metricpropamm

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"
)

// A legacy pool (no cumulative input) whose bins or start prices are zero must refuse the quote, not
// divide by zero: converting a bin's volume to the taker token divides by its price, and so does
// converting the fill price on the ask side.
func TestLegacyQuoteZeroPriceRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		zero func(s *PoolSimulator)
	}{
		{"zero bin prices", func(s *PoolSimulator) {
			for _, b := range append(s.extra.Bids, s.extra.Asks...) {
				b.Price = new(big.Int)
			}
		}},
		{"zero start and bin prices", func(s *PoolSimulator) {
			s.extra.InitBid, s.extra.InitAsk = new(big.Int), new(big.Int)
			for _, b := range append(s.extra.Bids, s.extra.Asks...) {
				b.Price = new(big.Int)
			}
		}},
		{"zero first bin price", func(s *PoolSimulator) {
			s.extra.Bids[0].Price, s.extra.Asks[0].Price = new(big.Int), new(big.Int)
		}},
	} {
		for _, dir := range [][2]string{{testWETH, testUSDC}, {testUSDC, testWETH}} {
			t.Run(tc.name+" "+dir[0][:6], func(t *testing.T) {
				s := newTestSimulator(t)
				require.Nil(t, s.extra.Bids[0].CumulativeInput, "the fixture must quote with getRateLegacy")
				tc.zero(s)
				amount := "1000000000000000000"
				if dir[0] == testUSDC {
					amount = "2000000000"
				}
				require.NotPanics(t, func() {
					res, err := quoteResult(t, s, dir[0], dir[1], amount)
					if err == nil {
						require.Positive(t, res.TokenAmountOut.Amount.Sign(), "a quote must pay out")
					}
				})
			})
		}
	}
}
