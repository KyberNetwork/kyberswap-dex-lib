package v1

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func createTestPoolSimulator() *PoolSimulator {
	extra := Extra{
		GradThreshold: uint256.NewInt(0),
		BuyTax:        uint256.NewInt(5),  // 5% buy tax
		SellTax:       uint256.NewInt(10), // 10% sell tax
		KLast:         uint256.NewInt(1500000),
		ReserveA:      uint256.NewInt(1500),
		ReserveB:      uint256.NewInt(1000),
	}
	extraBytes, _ := json.Marshal(extra)

	staticExtra := StaticExtra{
		BondingAddress: "0xF66DeA7b3e897cD44A5a231c61B6B4423d613259",
	}
	staticExtraBytes, _ := json.Marshal(staticExtra)

	entityPool := entity.Pool{
		Address:     "0xc321c3a7f730608b51e4747b72aeb18e0a3d32c4",
		Exchange:    string(valueobject.ExchangeVirtualFun),
		Type:        DexType,
		Tokens:      []*entity.PoolToken{{Address: "tokena"}, {Address: "tokenb"}},
		Reserves:    []string{"1000", "1000"},
		Extra:       string(extraBytes),
		StaticExtra: string(staticExtraBytes),
	}

	poolSimulator, err := NewPoolSimulator(entityPool)
	if err != nil {
		panic(err)
	}

	return poolSimulator
}

func TestNewPoolSimulator(t *testing.T) {
	t.Parallel()
	poolSimulator := createTestPoolSimulator()

	assert.NotNil(t, poolSimulator)
	assert.Equal(t, "0xc321c3a7f730608b51e4747b72aeb18e0a3d32c4", poolSimulator.Info.Address)
	assert.Equal(t, uint256.NewInt(5), poolSimulator.buyTax)
	assert.Equal(t, uint256.NewInt(10), poolSimulator.sellTax)
	assert.Equal(t, uint256.NewInt(1500000), poolSimulator.kLast)
	assert.Equal(t, uint256.NewInt(1500), poolSimulator.reserveA)
	assert.Equal(t, uint256.NewInt(1000), poolSimulator.reserveB)
	assert.Equal(t, "0xF66DeA7b3e897cD44A5a231c61B6B4423d613259", poolSimulator.bondingAddress)

}

func TestCalcAmountOut_SellToken(t *testing.T) {
	t.Parallel()
	poolSimulator := createTestPoolSimulator()

	amountIn, _ := uint256.FromBig(big.NewInt(187))
	params := testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{
			Token:  "tokena",
			Amount: amountIn.ToBig(),
		},
		TokenOut: "tokenb",
	}

	result, err := testutil.LegacySim{IPoolSim: poolSimulator}.CalcAmountOut(params)
	require.NoError(t, err)
	assert.NotNil(t, result)
	assert.Equal(t, "tokenb", result.TokenAmountOut.Token)
	assert.Equal(t, big.NewInt(100), result.TokenAmountOut.Amount)
}

func TestCalcAmountOut_BuyToken(t *testing.T) {
	t.Parallel()
	poolSimulator := createTestPoolSimulator()

	amountIn, _ := uint256.FromBig(big.NewInt(100))
	params := testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{
			Token:  "tokenb",
			Amount: amountIn.ToBig(),
		},
		TokenOut: "tokena",
	}

	result, err := testutil.LegacySim{IPoolSim: poolSimulator}.CalcAmountOut(params)
	require.NoError(t, err)
	assert.NotNil(t, result)
	assert.Equal(t, "tokena", result.TokenAmountOut.Token)
	assert.Equal(t, big.NewInt(131), result.TokenAmountOut.Amount)
}

func TestCalcAmountIn_SellExactOut(t *testing.T) {
	t.Parallel()
	poolSimulator := createTestPoolSimulator()

	amountOut, _ := uint256.FromBig(big.NewInt(100))
	params := testutil.CalcAmountInParams{
		TokenAmountOut: poolpkg.TokenAmount{
			Token:  "tokenb",
			Amount: amountOut.ToBig(),
		},
		TokenIn: "tokena",
	}

	result, err := testutil.LegacySim{IPoolSim: poolSimulator}.CalcAmountIn(params)
	require.NoError(t, err)
	assert.NotNil(t, result)
	assert.Equal(t, "tokena", result.TokenAmountIn.Token)
	assert.Equal(t, big.NewInt(187), result.TokenAmountIn.Amount)

	// Swap back the calculated input amount and verify the output
	_params := testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{
			Token:  "tokena",
			Amount: result.TokenAmountIn.Amount,
		},
		TokenOut: "tokenb",
	}

	_result, err := testutil.LegacySim{IPoolSim: poolSimulator}.CalcAmountOut(_params)
	require.NoError(t, err)
	assert.NotNil(t, _result)
	assert.Equal(t, "tokenb", _result.TokenAmountOut.Token)
	assert.Equal(t, amountOut.ToBig(), _result.TokenAmountOut.Amount)
}

func TestCalcAmountIn_BuyExactOut(t *testing.T) {
	t.Parallel()
	poolSimulator := createTestPoolSimulator()

	amountOut, _ := uint256.FromBig(big.NewInt(100))
	params := testutil.CalcAmountInParams{
		TokenAmountOut: poolpkg.TokenAmount{
			Token:  "tokena",
			Amount: amountOut.ToBig(),
		},
		TokenIn: "tokenb",
	}

	result, err := testutil.LegacySim{IPoolSim: poolSimulator}.CalcAmountIn(params)
	require.NoError(t, err)
	assert.NotNil(t, result)
	assert.Equal(t, "tokenb", result.TokenAmountIn.Token)
	assert.Equal(t, big.NewInt(74), result.TokenAmountIn.Amount)

	// Swap back the calculated input amount and verify the output
	_params := testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{
			Token:  "tokenb",
			Amount: result.TokenAmountIn.Amount,
		},
		TokenOut: "tokena",
	}

	_result, err := testutil.LegacySim{IPoolSim: poolSimulator}.CalcAmountOut(_params)
	require.NoError(t, err)
	assert.NotNil(t, _result)
	assert.Equal(t, "tokena", _result.TokenAmountOut.Token)
	assert.Equal(t, amountOut.ToBig(), _result.TokenAmountOut.Amount)
}

func TestUpdateBalance(t *testing.T) {
	t.Parallel()
	poolSimulator := createTestPoolSimulator()

	newReserveA := uint256.NewInt(1200)
	newReserveB := uint256.NewInt(800)
	swapInfo := SwapInfo{
		IsBuy:       true,
		NewReserveA: newReserveA,
		NewReserveB: newReserveB,
		NewBalanceA: newReserveA,
		NewBalanceB: newReserveB,
	}

	params := poolpkg.UpdateStateParams{
		SwapInfo: swapInfo,
	}

	poolSimulator.UpdateState(params)

	assert.Equal(t, *newReserveA, poolSimulator.Info.Reserves[0])
	assert.Equal(t, *newReserveB, poolSimulator.Info.Reserves[1])
	assert.Equal(t, newReserveA, poolSimulator.reserveA)
	assert.Equal(t, newReserveB, poolSimulator.reserveB)
}

func TestErrorCases(t *testing.T) {
	t.Parallel()
	poolSimulator := createTestPoolSimulator()

	t.Run("Insufficient Input Amount", func(t *testing.T) {
		params := testutil.CalcAmountOutParams{
			TokenAmountIn: poolpkg.TokenAmount{
				Token:  "tokena",
				Amount: big.NewInt(0),
			},
			TokenOut: "tokenb",
		}

		_, err := testutil.LegacySim{IPoolSim: poolSimulator}.CalcAmountOut(params)
		assert.Error(t, err)
		assert.Equal(t, ErrInsufficientInputAmount, err)
	})

	t.Run("Insufficient Output Amount", func(t *testing.T) {
		params := testutil.CalcAmountInParams{
			TokenAmountOut: poolpkg.TokenAmount{
				Token:  "tokena",
				Amount: big.NewInt(10000), // exceeds reserveOut
			},
			TokenIn: "tokenb",
		}

		_, err := testutil.LegacySim{IPoolSim: poolSimulator}.CalcAmountIn(params)
		assert.Error(t, err)
		assert.Equal(t, ErrInsufficientOutputAmount, err)
	})
}

func TestGetMetaInfo(t *testing.T) {
	t.Parallel()
	poolSimulator := createTestPoolSimulator()

	metaInfo := poolSimulator.GetMetaInfo("", "")
	poolMeta, ok := metaInfo.(PoolMeta)

	assert.True(t, ok)
	assert.Equal(t, uint64(0), poolMeta.BlockNumber)
}

// The pair's balance and curve reserve move by the same amount: a sell pays its tax out of the pair, a buy pays it
// before the pair.
func TestUpdateState_BalancesFollowTheCurveReserves(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"tokena", "tokenb"} {
		out := map[string]string{"tokena": "tokenb", "tokenb": "tokena"}[in]
		amtIn := poolpkg.TokenAmt{Token: in, Amount: *uint256.NewInt(187)}
		exactIn, err := createTestPoolSimulator().CalcAmtOut(poolpkg.CalcAmtOutParams{TokenAmountIn: amtIn, TokenOut: out})
		require.NoError(t, err)
		exactOut, err := createTestPoolSimulator().CalcAmtIn(poolpkg.CalcAmtInParams{
			TokenAmountOut: *exactIn.TokenAmountOut, TokenIn: in})
		require.NoError(t, err)

		for name, swapInfo := range map[string]any{"exact in": exactIn.SwapInfo, "exact out": exactOut.SwapInfo} {
			sim := createTestPoolSimulator() // reserves 1500/1000, balances 1000/1000
			sim.UpdateState(poolpkg.UpdateStateParams{SwapInfo: swapInfo})
			var a, b uint256.Int
			assert.Equal(t, "500", a.Sub(sim.reserveA, &sim.Info.Reserves[0]).Dec(), "%s %s", name, in)
			assert.Equal(t, "0", b.Sub(sim.reserveB, &sim.Info.Reserves[1]).Dec(), "%s %s", name, in)
		}
	}
}
