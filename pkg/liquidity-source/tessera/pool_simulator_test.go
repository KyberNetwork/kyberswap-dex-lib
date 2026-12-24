package tessera

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

const (
	testBase  = "0x1111111111111111111111111111111111111111"
	testQuote = "0x2222222222222222222222222222222222222222"
)

func newParitySim(t *testing.T) *PoolSimulator {
	t.Helper()
	return &PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Address:  "0xpool",
			Exchange: "tessera",
			Type:     DexType,
			Tokens:   []string{testBase, testQuote},
			Reserves: []uint256.Int{*uint256.NewInt(1_000_000_000), *uint256.NewInt(1_000_000_000)},
		}},
		extra: Extra{
			BaseToQuotePrefetches: []PrefetchRate{
				{AmountIn: uint256.NewInt(1000), Rate: uint256.NewInt(990)},
				{AmountIn: uint256.NewInt(10000), Rate: uint256.NewInt(9800)},
				{AmountIn: uint256.NewInt(100000), Rate: uint256.NewInt(95000)},
			},
			QuoteToBasePrefetches: []PrefetchRate{
				{AmountIn: uint256.NewInt(1000), Rate: uint256.NewInt(1010)},
				{AmountIn: uint256.NewInt(10000), Rate: uint256.NewInt(10100)},
				{AmountIn: uint256.NewInt(100000), Rate: uint256.NewInt(102000)},
			},
			TradingEnabled: true,
			IsInitialised:  true,
		},
	}
}

// TestCalcAmtOutGolden pins an exact prefetch point to its rate, so a core math change fails.
func TestCalcAmtOutGolden(t *testing.T) {
	t.Parallel()

	sim := newParitySim(t)
	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testBase, Amount: *uint256.NewInt(10000)},
		TokenOut:      testQuote,
	})
	require.NoError(t, err)
	require.Equal(t, "9800", res.TokenAmountOut.Amount.Dec())
}

func TestCalcAmtOutLimitBinds(t *testing.T) {
	t.Parallel()

	sim := newParitySim(t)
	limit := swaplimit.NewInventory(DexType, map[string]*uint256.Int{testQuote: uint256.NewInt(1)})
	_, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testBase, Amount: *uint256.NewInt(10000)},
		TokenOut:      testQuote,
		Limit:         limit,
	})
	require.ErrorIs(t, err, ErrSwapReverted)
}
