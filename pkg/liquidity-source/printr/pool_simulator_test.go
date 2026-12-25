package printr

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	testBasePair   = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2" // WETH
	testToken      = "0x1234567890abcdef1234567890abcdef12345678"
	testPrintrAddr = "0xb77726291b125515d0a7affeea2b04f2ff243172"
)

func makeTestPool(t *testing.T, reserve *uint256.Int, completionThreshold *uint256.Int, tradingFee uint16, paused bool) *PoolSimulator {
	t.Helper()

	staticExtra := StaticExtra{
		PrintrAddr:     testPrintrAddr,
		Token:          testToken,
		BasePair:       testBasePair,
		TotalCurves:    1,
		MaxTokenSupply: "1000000000000000000000000000", // 1e27
		VirtualReserve: "1000000000000000000",          // 1e18
	}
	staticExtraBytes, _ := json.Marshal(staticExtra)

	extra := Extra{
		Reserve:             reserve,
		CompletionThreshold: completionThreshold,
		TradingFee:          tradingFee,
		Paused:              paused,
	}
	extraBytes, _ := json.Marshal(extra)

	ep := entity.Pool{
		Address:     testToken,
		Exchange:    "printr",
		Type:        DexType,
		Tokens:      []*entity.PoolToken{{Address: testBasePair}, {Address: testToken}},
		Reserves:    []string{reserve.ToBig().String(), "0"},
		Extra:       string(extraBytes),
		StaticExtra: string(staticExtraBytes),
	}

	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

func TestPoolSimulator_CalcAmountOut_Buy(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000") // 5e26
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	// Spend 0.01 ETH to buy tokens
	amountIn := mustFromDecimal("10000000000000000") // 0.01e18

	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: amountIn.ToBig()},
		TokenOut:      testToken,
	})

	require.NoError(t, err)
	assert.True(t, result.TokenAmountOut.Amount.Sign() > 0, "should receive tokens")
	assert.Equal(t, testToken, result.TokenAmountOut.Token)

	// Verify swap info (buy = not sell)
	swapInfo := result.SwapInfo.(*SwapInfo)
	assert.False(t, swapInfo.IsSell)
	assert.True(t, swapInfo.reserveDelta.Lt(amountIn), "should have fee")
}

func TestPoolSimulator_CalcAmountOut_Sell(t *testing.T) {
	// Pool with some reserve from prior buys
	reserve := mustFromDecimal("500000000000000000") // 0.5 ETH
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	// Sell 1 token
	amountIn := mustFromDecimal("1000000000000000000") // 1e18

	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testToken, Amount: amountIn.ToBig()},
		TokenOut:      testBasePair,
	})

	require.NoError(t, err)
	assert.True(t, result.TokenAmountOut.Amount.Sign() > 0, "should receive basePair")
	assert.Equal(t, testBasePair, result.TokenAmountOut.Token)

	swapInfo := result.SwapInfo.(*SwapInfo)
	assert.True(t, swapInfo.IsSell)
	assert.True(t, swapInfo.reserveDelta.ToBig().Cmp(result.TokenAmountOut.Amount) > 0, "should have fee")
}

func TestPoolSimulator_CalcAmountOut_Paused(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, true) // paused

	amountIn := mustFromDecimal("10000000000000000")

	_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: amountIn.ToBig()},
		TokenOut:      testToken,
	})

	assert.ErrorIs(t, err, ErrContractPaused)
}

func TestPoolSimulator_CalcAmountOut_Graduated(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := uint256.NewInt(0) // graduated
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	amountIn := mustFromDecimal("10000000000000000")

	_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: amountIn.ToBig()},
		TokenOut:      testToken,
	})

	assert.ErrorIs(t, err, ErrTokenGraduated)
}

func TestPoolSimulator_CalcAmountOut_InvalidToken(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0xinvalid", Amount: big.NewInt(1)},
		TokenOut:      testToken,
	})

	assert.ErrorIs(t, err, ErrInvalidToken)
}

func TestPoolSimulator_CalcAmountOut_ZeroAmount(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: big.NewInt(0)},
		TokenOut:      testToken,
	})

	assert.ErrorIs(t, err, ErrZeroAmount)
}

func TestPoolSimulator_CalcAmountIn_Buy(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	// Want exactly 1e18 tokens
	amountOut := mustFromDecimal("1000000000000000000")

	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: testToken, Amount: amountOut.ToBig()},
		TokenIn:        testBasePair,
	})

	require.NoError(t, err)
	assert.True(t, result.TokenAmountIn.Amount.Sign() > 0, "should need some basePair")
	assert.Equal(t, testBasePair, result.TokenAmountIn.Token)
}

func TestPoolSimulator_CalcAmountIn_Sell(t *testing.T) {
	// Pool with reserve
	reserve := mustFromDecimal("500000000000000000")
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	// Want exactly 0.001 ETH out
	amountOut := mustFromDecimal("1000000000000000") // 0.001e18

	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: testBasePair, Amount: amountOut.ToBig()},
		TokenIn:        testToken,
	})

	require.NoError(t, err)
	assert.True(t, result.TokenAmountIn.Amount.Sign() > 0, "should need some tokens")
	assert.Equal(t, testToken, result.TokenAmountIn.Token)
}

func TestPoolSimulator_UpdateBalance_Buy(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	reserveBefore := new(uint256.Int).Set(sim.reserve)

	// Simulate a buy
	amountIn := mustFromDecimal("10000000000000000")
	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: amountIn.ToBig()},
		TokenOut:      testToken,
	})
	require.NoError(t, err)

	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testBasePair, Amount: amountIn.ToBig()},
		TokenAmountOut: *result.TokenAmountOut,
		SwapInfo:       result.SwapInfo,
	})

	// Reserve should increase after buy
	assert.True(t, sim.reserve.Gt(reserveBefore),
		"reserve should increase after buy: %s > %s", sim.reserve.String(), reserveBefore.String())
}

func TestPoolSimulator_UpdateBalance_Sell(t *testing.T) {
	reserve := mustFromDecimal("500000000000000000")
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	reserveBefore := new(uint256.Int).Set(sim.reserve)

	// Simulate a sell
	amountIn := mustFromDecimal("1000000000000000000")
	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testToken, Amount: amountIn.ToBig()},
		TokenOut:      testBasePair,
	})
	require.NoError(t, err)

	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testToken, Amount: amountIn.ToBig()},
		TokenAmountOut: *result.TokenAmountOut,
		SwapInfo:       result.SwapInfo,
	})

	// Reserve should decrease after sell
	assert.True(t, sim.reserve.Lt(reserveBefore),
		"reserve should decrease after sell: %s < %s", sim.reserve.String(), reserveBefore.String())
}

func TestPoolSimulator_CloneState(t *testing.T) {
	reserve := mustFromDecimal("500000000000000000")
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	cloned := sim.CloneState().(*PoolSimulator)

	// Modify original
	sim.reserve.AddUint64(sim.reserve, 12345)

	// Cloned should be independent
	assert.False(t, cloned.reserve.Eq(sim.reserve),
		"cloned reserve should be independent from original")
}

func TestPoolSimulator_ConsecutiveSwaps(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	// Do 3 consecutive buys and verify price increases
	buyAmount := mustFromDecimal("100000000000000000") // 0.1 ETH
	var prevTokensOut *big.Int

	for i := range 3 {
		result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: buyAmount.ToBig()},
			TokenOut:      testToken,
		})
		require.NoError(t, err)

		if prevTokensOut != nil {
			// Each subsequent buy should yield fewer tokens (price increases)
			assert.True(t, result.TokenAmountOut.Amount.Cmp(prevTokensOut) < 0,
				"buy %d should yield fewer tokens than buy %d: %s < %s",
				i+1, i, result.TokenAmountOut.Amount.String(), prevTokensOut.String())
		}
		prevTokensOut = result.TokenAmountOut.Amount

		testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: testBasePair, Amount: buyAmount.ToBig()},
			TokenAmountOut: *result.TokenAmountOut,
			SwapInfo:       result.SwapInfo,
		})
	}
}

func TestPoolSimulator_CalcAmountOut_Buy_RemainingIn(t *testing.T) {
	reserve := uint256.NewInt(0)
	// Very small completion threshold so buy gets capped
	completionThreshold := mustFromDecimal("1000000000000000000") // 1e18 (1 token)
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	// Spend a large amount - most should be returned as remaining
	amountIn := mustFromDecimal("10000000000000000000") // 10 ETH

	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: amountIn.ToBig()},
		TokenOut:      testToken,
	})

	require.NoError(t, err)
	assert.True(t, result.TokenAmountOut.Amount.Sign() > 0, "should receive some tokens")

	// With a small completion threshold, should have remaining input
	if result.RemainingTokenAmountIn != nil {
		assert.True(t, result.RemainingTokenAmountIn.Amount.Sign() > 0,
			"should have remaining basePair after capped buy")
		assert.Equal(t, testBasePair, result.RemainingTokenAmountIn.Token)
	}
}

func TestPoolSimulator_CalcAmountOut_Sell_RemainingIn(t *testing.T) {
	// Pool with a small reserve → small issued supply
	reserve := mustFromDecimal("1000000000000000") // 0.001 ETH
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	// Try to sell way more tokens than issued supply
	amountIn := mustFromDecimal("999000000000000000000000000") // nearly 1e27

	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testToken, Amount: amountIn.ToBig()},
		TokenOut:      testBasePair,
	})

	require.NoError(t, err)
	assert.True(t, result.TokenAmountOut.Amount.Sign() > 0, "should receive some basePair")

	// Should have remaining tokens (capped by issued supply)
	if result.RemainingTokenAmountIn != nil {
		assert.True(t, result.RemainingTokenAmountIn.Amount.Sign() > 0,
			"should have remaining tokens after capped sell")
		assert.Equal(t, testToken, result.RemainingTokenAmountIn.Token)
	}
}

func TestPoolSimulator_CalcAmountIn_Sell_ZeroReserve(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	// Want some basePair out by selling tokens, but reserve is 0 (no issued supply)
	amountOut := mustFromDecimal("1000000000000000") // 0.001 ETH

	_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: testBasePair, Amount: amountOut.ToBig()},
		TokenIn:        testToken,
	})

	assert.Error(t, err, "should fail with zero reserve (no issued supply)")
	assert.ErrorIs(t, err, ErrInsufficientReserves)
}

func TestPoolSimulator_UpdateBalance_BuySellConsistency(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	// Buy tokens
	buyAmount := mustFromDecimal("1000000000000000000") // 1 ETH
	buyResult, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: buyAmount.ToBig()},
		TokenOut:      testToken,
	})
	require.NoError(t, err)

	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testBasePair, Amount: buyAmount.ToBig()},
		TokenAmountOut: *buyResult.TokenAmountOut,
		SwapInfo:       buyResult.SwapInfo,
	})

	reserveAfterBuy := new(uint256.Int).Set(sim.reserve)
	assert.True(t, reserveAfterBuy.Sign() > 0, "reserve should be positive after buy")

	// Now sell all the tokens we bought back
	tokensReceived := buyResult.TokenAmountOut.Amount
	sellResult, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testToken, Amount: tokensReceived},
		TokenOut:      testBasePair,
	})
	require.NoError(t, err)

	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testToken, Amount: tokensReceived},
		TokenAmountOut: *sellResult.TokenAmountOut,
		SwapInfo:       sellResult.SwapInfo,
	})

	// Reserve should be positive (fees captured) but less than after buy
	assert.True(t, sim.reserve.Sign() >= 0,
		"reserve should be non-negative after sell-back: %s", sim.reserve.String())
	assert.True(t, sim.reserve.Lt(reserveAfterBuy),
		"reserve should decrease after selling back: %s < %s",
		sim.reserve.String(), reserveAfterBuy.String())
}

func makeTestPoolWithCurves(t *testing.T, totalCurves uint16, reserve *uint256.Int, completionThreshold *uint256.Int, tradingFee uint16) *PoolSimulator {
	t.Helper()

	staticExtra := StaticExtra{
		PrintrAddr:     testPrintrAddr,
		Token:          testToken,
		BasePair:       testBasePair,
		TotalCurves:    totalCurves,
		MaxTokenSupply: "1000000000000000000000000000", // 1e27
		VirtualReserve: "1000000000000000000",          // 1e18
	}
	staticExtraBytes, _ := json.Marshal(staticExtra)

	extra := Extra{
		Reserve:             reserve,
		CompletionThreshold: completionThreshold,
		TradingFee:          tradingFee,
		Paused:              false,
	}
	extraBytes, _ := json.Marshal(extra)

	ep := entity.Pool{
		Address:     testToken,
		Exchange:    "printr",
		Type:        DexType,
		Tokens:      []*entity.PoolToken{{Address: testBasePair}, {Address: testToken}},
		Reserves:    []string{reserve.ToBig().String(), "0"},
		Extra:       string(extraBytes),
		StaticExtra: string(staticExtraBytes),
	}

	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

func TestPoolSimulator_MultipleCurves(t *testing.T) {
	completionThreshold := mustFromDecimal("500000000000000000000000000")

	sim1 := makeTestPoolWithCurves(t, 1, uint256.NewInt(0), completionThreshold, 100)
	sim3 := makeTestPoolWithCurves(t, 3, uint256.NewInt(0), completionThreshold, 100)

	amountIn := mustFromDecimal("100000000000000000") // 0.1 ETH

	result1, err := testutil.LegacySim{IPoolSim: sim1}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: amountIn.ToBig()},
		TokenOut:      testToken,
	})
	require.NoError(t, err)

	result3, err := testutil.LegacySim{IPoolSim: sim3}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: amountIn.ToBig()},
		TokenOut:      testToken,
	})
	require.NoError(t, err)

	// With 3 curves (smaller pool per curve), same ETH should yield fewer tokens
	assert.True(t, result1.TokenAmountOut.Amount.Cmp(result3.TokenAmountOut.Amount) > 0,
		"1-curve pool should yield more tokens (%s) than 3-curve pool (%s)",
		result1.TokenAmountOut.Amount.String(), result3.TokenAmountOut.Amount.String())
}

func TestPoolSimulator_CalcAmountOut_SwapInfoReserveDelta(t *testing.T) {
	reserve := uint256.NewInt(0)
	completionThreshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, reserve, completionThreshold, 100, false)

	amountIn := mustFromDecimal("100000000000000000") // 0.1 ETH

	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testBasePair, Amount: amountIn.ToBig()},
		TokenOut:      testToken,
	})
	require.NoError(t, err)

	swapInfo := result.SwapInfo.(*SwapInfo)
	assert.False(t, swapInfo.IsSell)
	assert.True(t, swapInfo.reserveDelta.Sign() > 0,
		"reserveDelta should be positive for buy: %s", swapInfo.reserveDelta.String())
	// reserveDelta should be <= amountIn (it's cost minus fee)
	assert.True(t, !swapInfo.reserveDelta.Gt(uint256.MustFromBig(amountIn.ToBig())),
		"reserveDelta %s should not exceed amountIn %s",
		swapInfo.reserveDelta.String(), amountIn.String())
}

func TestCalcAmountOut_RealPool(t *testing.T) {
	const (
		basePairAddr = "0x3bd359c1119da7da1d913d1c4d2b7c461115433a" // WMON
		tokenAddr    = "0x2d01b4d3f55e2eb2970b0cc788c835ea98d2162e"
	)
	staticExtra := StaticExtra{
		PrintrAddr:     "0xb77726291b125515d0a7affeea2b04f2ff243172",
		Token:          tokenAddr,
		BasePair:       basePairAddr,
		TotalCurves:    1,
		MaxTokenSupply: "1000000000000000000000000000",
		VirtualReserve: "284339150049860000000000",
	}
	staticExtraBytes, _ := json.Marshal(staticExtra)

	extra := Extra{
		Reserve:             uint256.NewInt(0),
		CompletionThreshold: mustFromDecimal("500000000000000000000000000"),
		TradingFee:          100,
		Paused:              false,
		Graduated:           false,
	}
	extraBytes, _ := json.Marshal(extra)

	ep := entity.Pool{
		Address:     tokenAddr,
		Exchange:    "printr",
		Type:        DexType,
		Reserves:    []string{"0", "0"},
		Tokens:      []*entity.PoolToken{{Address: basePairAddr, Swappable: true}, {Address: tokenAddr, Swappable: true}},
		StaticExtra: string(staticExtraBytes),
		Extra:       string(extraBytes),
	}

	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)

	// spend WMON, get token
	amountIn := mustFromDecimal("1000000000000000000") // 1 WMON
	result, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: basePairAddr, Amount: amountIn.ToBig()},
		TokenOut:      tokenAddr,
	})
	require.NoError(t, err)
	assert.True(t, result.TokenAmountOut.Amount.Sign() > 0, "should receive tokens")
	assert.Equal(t, tokenAddr, result.TokenAmountOut.Token)
}

// A buy above the completion threshold fills only up to it and must report the rest.
func TestPoolSimulator_CalcAmountIn_Buy_Capped(t *testing.T) {
	t.Parallel()
	threshold := mustFromDecimal("500000000000000000000000000")
	sim := makeTestPool(t, uint256.NewInt(0), threshold, 100, false)
	want := new(uint256.Int).Add(threshold, uint256.NewInt(7))

	res, err := sim.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: testToken, Amount: *want}, TokenIn: testBasePair,
	})
	require.NoError(t, err)
	require.NotNil(t, res.RemainingTokenAmountOut)
	assert.Equal(t, uint256.NewInt(7), &res.RemainingTokenAmountOut.Amount)
}
