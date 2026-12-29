package lo1inch

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

// 500 left costs ceil(1.5) = 2, and 2 buys floor(666): the contract caps the fill at the 500 left.
func TestCalcAmtOut_PartialFillCappedAtRemaining(t *testing.T) {
	t.Parallel()
	sim, err := NewPoolSimulator(entity.Pool{
		Tokens:   []*entity.PoolToken{{Address: "a"}, {Address: "b"}},
		Reserves: []string{"1", "1"},
		Extra: marshalPoolExtra(&Extra{TakeToken0Orders: []*Order{{
			OrderHash:            "1",
			Maker:                "maker",
			MakerAsset:           "b",
			TakerAsset:           "a",
			RemainingMakerAmount: uint256.NewInt(500),
			MakerBalance:         uint256.NewInt(1000),
			MakerAllowance:       uint256.NewInt(1000),
			MakingAmount:         uint256.NewInt(1000),
			TakingAmount:         uint256.NewInt(3),
		}}}),
		StaticExtra: `{"token0":"a","token1":"b"}`,
	})
	require.NoError(t, err)

	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: "a", Amount: *uint256.NewInt(2)},
		TokenOut:      "b",
	})
	require.NoError(t, err)
	assert.Equal(t, "500", res.TokenAmountOut.Amount.Dec())
	assert.Equal(t, "0", res.SwapInfo.(SwapInfo).FilledOrders[0].RemainingMakerAmount.Dec())
}

// Without a swap limit a fill can pass the maker's balance or allowance: they stop at zero instead of wrapping.
func TestCalcAmtOut_MakerBalanceStopsAtZero(t *testing.T) {
	t.Parallel()
	sim, err := NewPoolSimulator(entity.Pool{
		Tokens:   []*entity.PoolToken{{Address: "a"}, {Address: "b"}},
		Reserves: []string{"1", "1"},
		Extra: marshalPoolExtra(&Extra{TakeToken0Orders: []*Order{{
			OrderHash:            "1",
			Maker:                "maker",
			MakerAsset:           "b",
			TakerAsset:           "a",
			RemainingMakerAmount: uint256.NewInt(1000),
			MakerBalance:         uint256.NewInt(100),
			MakerAllowance:       uint256.NewInt(200),
			MakingAmount:         uint256.NewInt(1000),
			TakingAmount:         uint256.NewInt(1000),
		}}}),
		StaticExtra: `{"token0":"a","token1":"b"}`,
	})
	require.NoError(t, err)

	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: "a", Amount: *uint256.NewInt(1000)},
		TokenOut:      "b",
	})
	require.NoError(t, err)
	filled := res.SwapInfo.(SwapInfo).FilledOrders[0]
	assert.Equal(t, "0", filled.MakerBalance.Dec())
	assert.Equal(t, "0", filled.MakerAllowance.Dec())
}

func TestGetMakerRemainingBalance_StopsAtZero(t *testing.T) {
	t.Parallel()
	limit := swaplimit.NewInventory(DexType, map[string]*uint256.Int{newMakerAndAsset("maker", "b"): uint256.NewInt(5)})
	filled := map[string]*uint256.Int{"maker": uint256.NewInt(8)}
	assert.Equal(t, "0", getMakerRemainingBalance(limit, filled, "maker", "b").Dec())
}
