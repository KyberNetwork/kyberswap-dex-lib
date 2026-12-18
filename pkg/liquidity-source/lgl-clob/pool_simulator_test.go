package lglclob

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	susdcPool      = `{"address":"0xc7723fe3df538f76a063eb5e62867960d236accf","swapFee":0.0003,"exchange":"xpress","type":"xpress","reserves":["9543508400000000000000000","75133739247"],"tokens":[{"address":"0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38","symbol":"S","decimals":18,"swappable":true},{"address":"0x29219dd400f2bf60e5a23d13be72b486d4038894","symbol":"USDC","decimals":6,"swappable":true}],"extra":"{\"b\":{\"p\":[\"3117\",\"3116\",\"3113\",\"3000\",\"2925\",\"2120\",\"1950\",\"1822\",\"1745\",\"890\"],\"s\":[\"933470\",\"2800410\",\"14935837\",\"121630\",\"81729\",\"4000720\",\"2468061\",\"269134\",\"1037263\",\"1048295\"]},\"a\":{\"p\":[\"3119\",\"3120\",\"3123\",\"3200\",\"3375\",\"3450\",\"4000\",\"4400\",\"4464\",\"4895\",\"5689\",\"6818\",\"7000\",\"13300\",\"19900\",\"30000\",\"100000000\"],\"s\":[\"933470\",\"8401546\",\"9334701\",\"45000\",\"10000\",\"15000\",\"172000\",\"2500\",\"212\",\"1202718\",\"1845777\",\"94259\",\"100\",\"11779\",\"200\",\"100\",\"300\"]}}","staticExtra":"{\"sX\":\"10000000000000000\",\"sY\":\"1\",\"eth\":true}","blockNumber":46254472}`
	susdcPoolEmpty = `{"address":"0xc7723fe3df538f76a063eb5e62867960d236accf","swapFee":0.0003,"exchange":"xpress","type":"xpress","reserves":["9543508400000000000000000","75133739247"],"tokens":[{"address":"0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38","symbol":"S","decimals":18,"swappable":true},{"address":"0x29219dd400f2bf60e5a23d13be72b486d4038894","symbol":"USDC","decimals":6,"swappable":true}],"extra":"{}","staticExtra":"{\"sX\":\"10000000000000000\",\"sY\":\"1\",\"eth\":true}","blockNumber":46254472}`
)

func TestPoolSimulator_CalcAmountOut_X_To_Y(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
		Amount: bignumber.NewBig10("1000000000000000000"), // 1 S
	}
	result, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "311606", result.TokenAmountOut.Amount.String())
	assert.Equal(t, "0x29219dd400f2bf60e5a23d13be72b486d4038894", result.TokenAmountOut.Token)
	assert.Equal(t, "94", result.Fee.Amount.String()) // 0.0003%
	assert.Equal(t, "0x29219dd400f2bf60e5a23d13be72b486d4038894", result.Fee.Token)
	assert.Equal(t, "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38", result.RemainingTokenAmountIn.Token)
	assert.Equal(t, "0", result.RemainingTokenAmountIn.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.LtUint64(890))

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})
	assert.Equal(t, "3117", poolSim.Bids.ArrayPrices[0].String())
	assert.Equal(t, "933370", poolSim.Bids.ArrayShares[0].String()) // 933470 - 100 = 933370
	assert.Equal(t, "3119", poolSim.Asks.ArrayPrices[0].String())
	assert.Equal(t, "933470", poolSim.Asks.ArrayShares[0].String())
}

func TestPoolSimulator_CalcAmountOut_X_To_Y_FillBid(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
		Amount: bignumber.NewBig10("9334700000000000000000"), // 9334.70 S
	}
	result, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "0", result.RemainingTokenAmountIn.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.LtUint64(890))

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})
	assert.Equal(t, "2800410", poolSim.Bids.ArrayShares[0].String())
	assert.Equal(t, "3116", poolSim.Bids.ArrayPrices[0].String())
}

func TestPoolSimulator_CalcAmountOut_X_To_Y_FillAll(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
		Amount: bignumber.NewBig10("276965490000000000000000"), // 27696.549 S
	}
	_, err = poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.ErrorIs(t, err, ErrExceededSafetyBuffer)
}

func TestPoolSimulator_CalcAmountOut_X_To_Y_FillAllWithRemainder(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
		Amount: bignumber.NewBig10("276965500000000000000000"), // 27696.550 S
	}
	_, err = poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.ErrorIs(t, err, ErrExceededSafetyBuffer)
}

func TestPoolSimulator_CalcAmountOut_X_To_Y_WithDust(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
		Amount: bignumber.NewBig10("1000000000000000123"), // 1 S + dust
	}
	result, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "311606", result.TokenAmountOut.Amount.String())
	assert.Equal(t, "94", result.Fee.Amount.String()) // 0.0003%
	assert.Equal(t, "123", result.RemainingTokenAmountIn.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.LtUint64(890))

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})
	assert.Equal(t, "3117", poolSim.Bids.ArrayPrices[0].String())
	assert.Equal(t, "933370", poolSim.Bids.ArrayShares[0].String()) // 933470 - 100 = 933370
}

func TestPoolSimulator_CalcAmountOut_X_To_Y_EmptyPool(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPoolEmpty), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
		Amount: bignumber.NewBig10("1000000000000000000"), // 1 S
	}
	_, err = poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.Error(t, err)
}

func TestPoolSimulator_CalcAmountOut_Y_To_X(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x29219dd400f2bf60e5a23d13be72b486d4038894",
		Amount: bignumber.NewBig10("998380"), // 0.998080 USDC + 0.0003 USDC (fee)
	}
	result, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "3200000000000000000", result.TokenAmountOut.Amount.String()) // 3.2 S
	assert.Equal(t, "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38", result.TokenAmountOut.Token)
	assert.Equal(t, "300", result.Fee.Amount.String()) // 0.0003%
	assert.Equal(t, "0x29219dd400f2bf60e5a23d13be72b486d4038894", result.Fee.Token)
	assert.Equal(t, "0x29219dd400f2bf60e5a23d13be72b486d4038894", result.RemainingTokenAmountIn.Token)
	assert.Equal(t, "0", result.RemainingTokenAmountIn.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.GtUint64(100000000))

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})
	assert.Equal(t, "933150", poolSim.Asks.ArrayShares[0].String()) // 933470 - 320 = 933150
	assert.Equal(t, "3119", poolSim.Asks.ArrayPrices[0].String())
	assert.Equal(t, "3117", poolSim.Bids.ArrayPrices[0].String())
	assert.Equal(t, "933470", poolSim.Bids.ArrayShares[0].String())
}

func TestPoolSimulator_CalcAmountOut_Y_To_X_FillAsk(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x29219dd400f2bf60e5a23d13be72b486d4038894",
		Amount: bignumber.NewBig10("2912366378"), // 2911.492930 USDC + 0.873448 USDC (fee)
	}
	result, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "9334700000000000000000", result.TokenAmountOut.Amount.String()) // 9334.70 S
	assert.Equal(t, "873448", result.Fee.Amount.String())                            // 0.0003%
	assert.Equal(t, "0", result.RemainingTokenAmountIn.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.GtUint64(100000000))

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})
	assert.Equal(t, "8401546", poolSim.Asks.ArrayShares[0].String())
	assert.Equal(t, "3120", poolSim.Asks.ArrayPrices[0].String())
}

func TestPoolSimulator_CalcAmountOut_Y_To_X_FillAll(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x29219dd400f2bf60e5a23d13be72b486d4038894",
		Amount: bignumber.NewBig10("106432882855"), // 106400.962566 USDC + 31.920289 USDC (fee)
	}
	result, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "220696620000000000000000", result.TokenAmountOut.Amount.String()) // 220696.62 S
	assert.Equal(t, "31920289", result.Fee.Amount.String())                            // 0.0003%
	assert.Equal(t, "0", result.RemainingTokenAmountIn.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.GtUint64(100000000))

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})
	assert.Equal(t, 0, len(poolSim.Asks.ArrayShares))
	assert.Equal(t, 0, len(poolSim.Asks.ArrayPrices))
}

func TestPoolSimulator_CalcAmountOut_Y_To_X_FillAllWithRemainder(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x29219dd400f2bf60e5a23d13be72b486d4038894",
		Amount: bignumber.NewBig10("106432882856"), // 106400.962566 USDC + 31.920289 USDC (fee) + 0.000001 USDC
	}
	result, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "220696620000000000000000", result.TokenAmountOut.Amount.String()) // 220696.62 S
	assert.Equal(t, "31920289", result.Fee.Amount.String())                            // 0.0003%
	assert.Equal(t, "1", result.RemainingTokenAmountIn.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.GtUint64(100000000))

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})
	assert.Equal(t, 0, len(poolSim.Asks.ArrayShares))
	assert.Equal(t, 0, len(poolSim.Asks.ArrayPrices))
}

func TestPoolSimulator_CalcAmountOut_Y_To_X_WithDust(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x29219dd400f2bf60e5a23d13be72b486d4038894",
		Amount: bignumber.NewBig10("998381"), // 0.998080 USDC + 0.0003 USDC (fee) + 0.000001 USDC
	}
	result, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "3200000000000000000", result.TokenAmountOut.Amount.String()) // 3.2 S
	assert.Equal(t, "300", result.Fee.Amount.String())                            // 0.0003%
	assert.Equal(t, "1", result.RemainingTokenAmountIn.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.GtUint64(100000000))

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})
	assert.Equal(t, "933150", poolSim.Asks.ArrayShares[0].String()) // 933470 - 320 = 933150
	assert.Equal(t, "3119", poolSim.Asks.ArrayPrices[0].String())
}

func TestPoolSimulator_CalcAmountOut_Y_To_X_EmptyPool(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPoolEmpty), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x29219dd400f2bf60e5a23d13be72b486d4038894",
		Amount: bignumber.NewBig10("998380"),
	}
	_, err = poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
	})
	require.Error(t, err)
}

func TestPoolSimulator_UpdateBalance(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	_ = json.Unmarshal([]byte(susdcPool), poolEntity)
	poolSim, _ := NewPoolSimulator(*poolEntity)

	tokenAmtIn := pool.TokenAmount{
		Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
		Amount: bignumber.NewBig10("1000000000000000000"), // 1 S
	}
	result, _ := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})

	tokenAmtIn = pool.TokenAmount{
		Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
		Amount: bignumber.NewBig10("9333700000000000000000"), // 9333.70 S
	}
	result, _ = poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: tokenAmtIn,
		TokenOut:      "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})

	poolSim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmtIn,
		TokenAmountOut: *result.TokenAmountOut,
		Fee:            *result.Fee,
		SwapInfo:       result.SwapInfo,
	})
	assert.Equal(t, "2800410", poolSim.Bids.ArrayShares[0].String())
	assert.Equal(t, "3116", poolSim.Bids.ArrayPrices[0].String())
}

// CalcAmountIn tests — exact-out direction, verifying inverse of CalcAmountOut.

func TestPoolSimulator_CalcAmountIn_Y_To_X(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	// Want 3.2 S (tokenX). From CalcAmountOut: amtIn=998380 USDC produces 3.2 S.
	result, err := poolSim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{
			Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
			Amount: bignumber.NewBig10("3200000000000000000"),
		},
		TokenIn: "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "998380", result.TokenAmountIn.Amount.String())
	assert.Equal(t, "0x29219dd400f2bf60e5a23d13be72b486d4038894", result.TokenAmountIn.Token)
	assert.Equal(t, "300", result.Fee.Amount.String())
	assert.Equal(t, "0", result.RemainingTokenAmountOut.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.GtUint64(100000000))
}

func TestPoolSimulator_CalcAmountIn_X_To_Y(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	// Want 311606 USDC (tokenY). From CalcAmountOut: amtIn=1e18 S produces 311606 USDC.
	result, err := poolSim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{
			Token:  "0x29219dd400f2bf60e5a23d13be72b486d4038894",
			Amount: bignumber.NewBig10("311606"),
		},
		TokenIn: "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "1000000000000000000", result.TokenAmountIn.Amount.String())
	assert.Equal(t, "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38", result.TokenAmountIn.Token)
	assert.Equal(t, "94", result.Fee.Amount.String())
	assert.Equal(t, "0", result.RemainingTokenAmountOut.Amount.String())
	assert.True(t, result.SwapInfo.(SwapInfo).PriceLimit.LtUint64(890))
}

func TestPoolSimulator_CalcAmountIn_Y_To_X_FillLevel(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	// Want exactly 9334.70 S (fills all of asks level 0).
	// From CalcAmountOut: amtIn=2912366378 USDC produces 9334700000000000000000 S, fee=873448.
	result, err := poolSim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{
			Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
			Amount: bignumber.NewBig10("9334700000000000000000"),
		},
		TokenIn: "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "2912366378", result.TokenAmountIn.Amount.String())
	assert.Equal(t, "873448", result.Fee.Amount.String())
	assert.Equal(t, "0", result.RemainingTokenAmountOut.Amount.String())
}

func TestPoolSimulator_CalcAmountIn_InsufficientLiquidity(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPool), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	// Ask for more S than the entire ask book can provide.
	_, err = poolSim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{
			Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
			Amount: bignumber.NewBig10("9999999999999999999999999"),
		},
		TokenIn: "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.ErrorIs(t, err, ErrInsufficientLiquidity)
}

func TestPoolSimulator_CalcAmountIn_EmptyPool(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	err := json.Unmarshal([]byte(susdcPoolEmpty), poolEntity)
	require.NoError(t, err)

	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	_, err = poolSim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{
			Token:  "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
			Amount: bignumber.NewBig10("1000000000000000000"),
		},
		TokenIn: "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.ErrorIs(t, err, ErrEmptyOrders)
}

// CalcAmountIn → CalcAmountOut round-trip: amtOut from CalcAmountOut must be >= desired.
func TestPoolSimulator_CalcAmountIn_RoundTrip_Y_To_X(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	require.NoError(t, json.Unmarshal([]byte(susdcPool), poolEntity))
	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	desiredOut := bignumber.NewBig10("5000000000000000000") // 5 S

	inResult, err := poolSim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38", Amount: desiredOut},
		TokenIn:        "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.NoError(t, err)

	outResult, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0x29219dd400f2bf60e5a23d13be72b486d4038894", Amount: inResult.TokenAmountIn.Amount},
		TokenOut:      "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
	})
	require.NoError(t, err)
	assert.True(t, outResult.TokenAmountOut.Amount.Cmp(desiredOut) >= 0, "CalcAmountOut must produce at least desired")
}

func TestPoolSimulator_CalcAmountIn_RoundTrip_X_To_Y(t *testing.T) {
	t.Parallel()

	poolEntity := new(entity.Pool)
	require.NoError(t, json.Unmarshal([]byte(susdcPool), poolEntity))
	poolSim, err := NewPoolSimulator(*poolEntity)
	require.NoError(t, err)

	desiredOut := bignumber.NewBig10("500000") // 0.5 USDC

	inResult, err := poolSim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0x29219dd400f2bf60e5a23d13be72b486d4038894", Amount: desiredOut},
		TokenIn:        "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38",
	})
	require.NoError(t, err)

	outResult, err := poolSim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38", Amount: inResult.TokenAmountIn.Amount},
		TokenOut:      "0x29219dd400f2bf60e5a23d13be72b486d4038894",
	})
	require.NoError(t, err)
	assert.True(t, outResult.TokenAmountOut.Amount.Cmp(desiredOut) >= 0, "CalcAmountOut must produce at least desired")
}

// BenchmarkRoundFloat-16    14106196    123.6  ns/op
// BenchmarkRound-16         96619128     12.32 ns/op
func BenchmarkRound(b *testing.B) {
	a, c := uint256.NewInt(1234567891), uint256.NewInt(12345)
	for range b.N {
		round(a, 6, true)
		round(c, 6, false)
	}
}

func TestPoolSimulator_CalcAmountOut_GasByLevels(t *testing.T) {
	t.Parallel()

	// withMakerQuoteGas is the WXTZ/USDC pool with its market maker's quote
	// measured as makerQuoteGas.
	withMakerQuoteGas := func(t *testing.T, makerQuoteGas *MakerQuoteGas) *PoolSimulator {
		t.Helper()
		var ep entity.Pool
		require.NoError(t, json.Unmarshal([]byte(wxtzUsdcPoolJSON), &ep))
		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(ep.Extra), &extra))
		extra.MakerQuoteGas = makerQuoteGas
		data, err := json.Marshal(extra)
		require.NoError(t, err)
		ep.Extra = string(data)
		sim, err := NewPoolSimulator(ep)
		require.NoError(t, err)
		return sim
	}
	// gasFor sells amountIn WXTZ, filling the pool's bids.
	gasFor := func(t *testing.T, sim *PoolSimulator, amountIn string) int64 {
		t.Helper()
		res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{
				Token:  "0xc9b53ab2679f573e480d01e0f49e2b5cfb7a3eab",
				Amount: bignumber.NewBig10(amountIn),
			},
			TokenOut: "0x796ea11fa2dd751ed01b53c372ffdb4aaa8f00f9",
		})
		require.NoError(t, err)
		return res.Gas
	}
	// The best bid holds 18826 shares of 0.1 WXTZ, so 100 WXTZ fills within it
	// and 3000 WXTZ empties it and fills into the next.
	const oneLevel, twoLevels = "100000000000000000000", "3000000000000000000000"

	tests := []struct {
		name     string
		sim      func(t *testing.T) *PoolSimulator
		one, two int64
	}{
		{
			name: "a pool without a market maker keeps the original estimate",
			sim: func(t *testing.T) *PoolSimulator {
				return mustNewSim(t, wxtzUsdcPoolJSON)
			},
			one: 494_222,
			two: 574_238,
		},
		{
			name: "a measured side pays its market maker's quote and the rest of the order",
			sim: func(t *testing.T) *PoolSimulator {
				return withMakerQuoteGas(t, &MakerQuoteGas{Bids: &LevelGas{First: 231_726, Next: 54_950}})
			},
			one: 231_726 + orderGas,
			two: 231_726 + 54_950 + orderGas + orderGasPerLevel,
		},
		{
			name: "a side whose quote was not measured pays unmeasuredMakerQuote",
			sim: func(t *testing.T) *PoolSimulator {
				return withMakerQuoteGas(t, &MakerQuoteGas{Asks: &LevelGas{First: 224_416, Next: 54_973}})
			},
			one: unmeasuredMakerQuote.First + orderGas,
			two: unmeasuredMakerQuote.First + unmeasuredMakerQuote.Next + orderGas + orderGasPerLevel,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sim := tt.sim(t)
			assert.Equal(t, tt.one, gasFor(t, sim, oneLevel))
			assert.Equal(t, tt.two, gasFor(t, sim, twoLevels))
		})
	}
}

// TestPoolSimulator_SharedMakerLimit checks that the pools of one market maker
// share what it can pay. It posts its whole balance on each pool's book, so
// without a shared limit an order through two of its pools is quoted up to
// twice what it holds, and the later pool under-fills on chain.
func TestPoolSimulator_SharedMakerLimit(t *testing.T) {
	t.Parallel()

	const maker = "0x125f12a1938b97f11fdc35b1a5fb4d5217cda50b"
	newSim := func(address, maker string) *PoolSimulator {
		var ep entity.Pool
		require.NoError(t, json.Unmarshal([]byte(wxtzWethPoolJSON), &ep))
		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(ep.Extra), &extra))
		extra.Maker = maker
		extraBytes, err := json.Marshal(extra)
		require.NoError(t, err)
		ep.Address, ep.Extra = address, string(extraBytes)
		sim, err := NewPoolSimulator(ep)
		require.NoError(t, err)
		return sim
	}
	first, second, plain := newSim("0x01", maker), newSim("0x02", maker), newSim("0x03", "")

	// An order's limits are merged from every pool's, keeping the most each key shows.
	limits := map[string]*big.Int{}
	for _, sim := range []*PoolSimulator{first, second, plain} {
		for key, limit := range sim.CalculateLimit() {
			if old, ok := limits[key]; !ok || old.Cmp(limit) < 0 {
				limits[key] = limit
			}
		}
	}
	require.Len(t, limits, 2, "the pools of one market maker share its keys, and a pool without one has none")
	limit := pool.AsSwapLimitBig(swaplimit.NewInventory(valueobject.ExchangeHanji, swaplimit.ToU256Balances(limits)))

	wxtz, weth := first.Info.Tokens[0], first.Info.Tokens[1]
	quote := func(sim *PoolSimulator, amount string, limit pool.SwapLimitBig) (pool.TokenAmount,
		*pool.CalcAmountOutResult, error) {
		tokenAmountIn := pool.TokenAmount{Token: wxtz, Amount: bignumber.NewBig10(amount)}
		result, err := sim.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: tokenAmountIn, TokenOut: weth,
			Limit: limit})
		return tokenAmountIn, result, err
	}
	sell := func(sim *PoolSimulator, amount string) error {
		tokenAmountIn, result, err := quote(sim, amount, limit)
		if err == nil {
			sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: tokenAmountIn,
				TokenAmountOut: *result.TokenAmountOut, Fee: *result.Fee, SwapInfo: result.SwapInfo, SwapLimitBig: limit})
		}
		return err
	}

	// 12000 WXTZ takes about 60% of the WETH a book shows, within one pool's safety buffer.
	require.NoError(t, sell(first, "12000000000000000000000"))

	// The second pool would pay it from what the first already took.
	_, _, err := quote(second, "12000000000000000000000", limit)
	assert.ErrorIs(t, err, pool.ErrNotEnoughInventory)
	_, _, err = quote(second, "12000000000000000000000", nil)
	assert.NoError(t, err, "its own book alone allows it")

	// What is left of the market maker's safety buffer still goes through it.
	assert.NoError(t, sell(second, "1000000000000000000000"))

	// A pool without a market maker is not limited by one.
	assert.NoError(t, sell(plain, "12000000000000000000000"))
}

// TestPoolSimulator_QuotesTheFill sells 33028 cbBTC sats to monad's cbBTC/WMON
// pool at block 125910244, as Lens read it in testdata/lens_monad_book.hex. On
// chain that sell fills at the quoter's best bid of 5867660 for
// 1937776947720000000000 WMON, where the book's own best bid of 5885320 would
// quote 1943609109251040000000, 0.3% more than the pool pays. Monad is
// configured as QuoterFills, so the tracker keeps the quoter's book.
func TestPoolSimulator_QuotesTheFill(t *testing.T) {
	t.Parallel()

	state, err := decodeState(loadLensAnswer(t, "testdata/lens_monad_book.hex"))
	require.NoError(t, err)
	book := state.quoterBook()
	extra, err := json.Marshal(Extra{OrderBook: book})
	require.NoError(t, err)
	// The reserves are what the tracker sums of the book.
	var reserveX, reserveY uint256.Int
	for i, shares := range book.Bids.ArrayShares {
		reserveY.Add(&reserveY, new(uint256.Int).Mul(shares, book.Bids.ArrayPrices[i]))
	}
	for _, shares := range book.Asks.ArrayShares {
		reserveX.Add(&reserveX, shares)
	}
	reserveY.Mul(&reserveY, uint256.NewInt(1e10))

	const cbBTC, wmon = "0xd18b7ec58cdf4876f6afebd3ed1730e4ce10414b", "0x3bd359c1119da7da1d913d1c4d2b7c461115433a"
	sim, err := NewPoolSimulator(entity.Pool{
		Address:     "0x012e06b56eee881603e47748931dc38efabf54ef",
		Exchange:    valueobject.ExchangeHanji,
		Type:        DexType,
		SwapFee:     0.0001,
		Reserves:    entity.PoolReserves{reserveX.Dec(), reserveY.Dec()},
		Tokens:      []*entity.PoolToken{{Address: cbBTC, Decimals: 8}, {Address: wmon, Decimals: 18}},
		Extra:       string(extra),
		StaticExtra: `{"sX":"1","sY":"10000000000","n":true}`,
	})
	require.NoError(t, err)

	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: cbBTC, Amount: big.NewInt(33028)},
		TokenOut:      wmon,
	})
	require.NoError(t, err)
	// The pool rounds its fee up in units of 1e10 WMON wei, so the fill is at most one of them below the quote.
	filled := bignumber.NewBig10("1937776947720000000000")
	over := new(big.Int).Sub(res.TokenAmountOut.Amount, filled)
	assert.True(t, over.Sign() >= 0 && over.Cmp(big.NewInt(1e10)) < 0, "quoted %s, filled %s",
		res.TokenAmountOut.Amount, filled)

	// The deepest bid rests at 1, and the pool rejects a sell's price limit of 0.
	assert.Equal(t, uint64(1), res.SwapInfo.(SwapInfo).PriceLimit.Uint64())
	in, err := sim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: wmon, Amount: filled},
		TokenIn:        cbBTC,
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(1), in.SwapInfo.(SwapInfo).PriceLimit.Uint64())
}
