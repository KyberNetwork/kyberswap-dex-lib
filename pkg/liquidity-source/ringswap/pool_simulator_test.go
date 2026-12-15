package ringswap

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name              string
		poolSimulator     PoolSimulator
		swapLimit         poolpkg.SwapLimitBig
		tokenAmountIn     poolpkg.TokenAmount
		tokenOut          string
		expectedAmountOut *big.Int
		expectedError     error
	}{
		{
			name: "[swap0to1] it should return correct amountOut and fee",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
						Reserves: []*big.Int{bignumber.NewBig("10089138480746"), bignumber.NewBig("10066716097576"), big.NewInt(1), big.NewInt(1)},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("10089138480746"),
					Reserve1: bignumber.NewBig("10066716097576"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("10089138480746"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("10066716097576"),
			}))),
			tokenAmountIn: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("125224746"),
				Token:  "0x25f233c3e3676f9e900a89644a3fe5404d643c84",
			},
			tokenOut:          "0x4300000000000000000000000000000000000004",
			expectedAmountOut: bignumber.NewBig("124570062"),
			expectedError:     nil,
		},
		{
			name: "[swap1to0] it should return correct amountOut and fee",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address: "0x576cea6d4461fcb3a9d43e922c9b54c0f791599a",
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
						Reserves: []*big.Int{bignumber.NewBig("70361282326226590645832"), bignumber.NewBig("54150601005"), big.NewInt(1), big.NewInt(1)},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("70361282326226590645832"),
					Reserve1: bignumber.NewBig("54150601005"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("54150601005"),
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("70361282326226590645832"),
			}))),
			tokenAmountIn: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("124570062"),
				Token:  "0x4300000000000000000000000000000000000004",
			},
			tokenOut:          "0x25f233c3e3676f9e900a89644a3fe5404d643c84",
			expectedAmountOut: bignumber.NewBig("161006857684289764421"),
			expectedError:     nil,
		},
		{
			name: "[swapWrapped0toOriginal1] it should return correct amountOut when swapping from wrapped token 0 to original token 1",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []*big.Int{bignumber.NewBig("5000000000"), bignumber.NewBig("3000000000"), big.NewInt(1), big.NewInt(1)},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("5000000000"),
					Reserve1: bignumber.NewBig("3000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("3000000000"),
			}))),
			tokenAmountIn: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("5000000"),
				Token:  "0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
			},
			tokenOut:          "0x4300000000000000000000000000000000000004", // Original token 1
			expectedAmountOut: bignumber.NewBig("2988020"),
			expectedError:     nil,
		},
		{
			name: "[swapOriginal0toWrapped1] it should return correct amountOut when swapping from original token 0 to wrapped token 1",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []*big.Int{bignumber.NewBig("5000000000"), bignumber.NewBig("3000000000"), big.NewInt(1), big.NewInt(1)},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("5000000000"),
					Reserve1: bignumber.NewBig("3000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("3000000000"),
			}))),
			tokenAmountIn: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("2000000"),
				Token:  "0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
			},
			tokenOut:          "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
			expectedAmountOut: bignumber.NewBig("1195923"),
			expectedError:     nil,
		},
		{
			name: "[swapWrapped0toOriginal0] it should return an error when trying to swap from wrapped token 0 to original token 0",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []*big.Int{bignumber.NewBig("5000000000"), bignumber.NewBig("3000000000"), big.NewInt(1), big.NewInt(1)},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("5000000000"),
					Reserve1: bignumber.NewBig("3000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("3000000000"),
			}))),
			tokenAmountIn: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("5000000"),
				Token:  "0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
			},
			tokenOut:          "0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
			expectedAmountOut: nil,
			expectedError:     ErrTokenSwapNotAllowed,
		},
		{
			name: "[swapOriginal0toWrapped0] it should return an error when trying to swap from original token 0 to wrapped token 0",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []*big.Int{bignumber.NewBig("5000000000"), bignumber.NewBig("3000000000"), big.NewInt(1), big.NewInt(1)},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("5000000000"),
					Reserve1: bignumber.NewBig("3000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("3000000000"),
			}))),
			tokenAmountIn: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("1000000"),
				Token:  "0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
			},
			tokenOut:          "0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
			expectedAmountOut: nil,
			expectedError:     ErrTokenSwapNotAllowed,
		},
		{
			name: "[swap0to1] it should return an error when amountOut exceed the original reserve",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []*big.Int{bignumber.NewBig("5000000000"), bignumber.NewBig("3000000000"), big.NewInt(1), big.NewInt(1)},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("5000000000"),
					Reserve1: bignumber.NewBig("1000000"), // smaller than expected amountOut (1195923)
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000"),
			}))),
			tokenAmountIn: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("2000000"),
				Token:  "0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
			},
			tokenOut:          "0x4300000000000000000000000000000000000004", // Original token 1
			expectedAmountOut: bignumber.NewBig("1195923"),
			expectedError:     uniswapv2.ErrInsufficientLiquidity,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := testutil.MustConcurrentSafe(t, func() (*poolpkg.CalcAmountOutResult, error) {
				return tc.poolSimulator.CalcAmountOut(poolpkg.CalcAmountOutParams{
					TokenAmountIn: tc.tokenAmountIn,
					TokenOut:      tc.tokenOut,
					Limit:         tc.swapLimit,
				})
			})

			if tc.expectedError != nil {
				assert.ErrorIs(t, tc.expectedError, err)
			} else {
				assert.Equal(t, tc.expectedAmountOut, result.TokenAmountOut.Amount)
			}
		})
	}
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name             string
		poolSimulator    PoolSimulator
		swapLimit        poolpkg.SwapLimitBig
		tokenAmountOut   poolpkg.TokenAmount
		tokenIn          string
		expectedAmountIn *big.Int
		expectedError    error
	}{
		{
			name: "[swap0to1] it should return correct amountIn and fee",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
							"0xdac17f958d2ee523a2206206994597c13d831ec7",
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
						Reserves: []*big.Int{bignumber.NewBig("100000000"), bignumber.NewBig("100000000"), bignumber.One, bignumber.One},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("100000000"),
					Reserve1: bignumber.NewBig("100000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("100000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("100000000"),
			}))),
			tokenAmountOut: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("20000000"),
				Token:  "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
			},
			tokenIn:          "0xdac17f958d2ee523a2206206994597c13d831ec7",
			expectedAmountIn: bignumber.NewBig("25075226"),
			expectedError:    nil,
		},
		{
			name: "[swap1to0] it should return correct amountIn and fee",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address: "0x576cea6d4461fcb3a9d43e922c9b54c0f791599a",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
							"0xdac17f958d2ee523a2206206994597c13d831ec7",
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
						Reserves: []*big.Int{bignumber.NewBig("100000000000000000000"), bignumber.NewBig("100000000000000000000"), bignumber.One, bignumber.One},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("100000000000000000000"),
					Reserve1: bignumber.NewBig("100000000000000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("100000000000000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("100000000000000000000"),
			}))),
			tokenAmountOut: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("20000000"),
				Token:  "0xdac17f958d2ee523a2206206994597c13d831ec7",
			},
			tokenIn:          "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
			expectedAmountIn: bignumber.NewBig("20060181"),
			expectedError:    nil,
		},
		{
			name: "[swap0to1] it should return an error when amountOut exceed the original reserve",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []*big.Int{bignumber.NewBig("5000000000"), bignumber.NewBig("3000000000"), big.NewInt(1), big.NewInt(1)},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: bignumber.NewBig("1000000"), // smaller than expected amountOut (2000000)
					Reserve1: bignumber.NewBig("5000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("5000000000"),
			}))),
			tokenAmountOut: poolpkg.TokenAmount{
				Amount: bignumber.NewBig("2000000"),
				Token:  "0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
			},
			tokenIn:          "0x4300000000000000000000000000000000000004", // Original token 1
			expectedAmountIn: bignumber.NewBig("1195923"),
			expectedError:    uniswapv2.ErrInsufficientLiquidity,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := tc.poolSimulator.CalcAmountIn(poolpkg.CalcAmountInParams{
				TokenAmountOut: tc.tokenAmountOut,
				TokenIn:        tc.tokenIn,
				Limit:          tc.swapLimit,
			})

			if tc.expectedError != nil {
				assert.ErrorIs(t, tc.expectedError, err)
			} else {
				assert.Equal(t, tc.expectedAmountIn, result.TokenAmountIn.Amount)
			}
		})
	}
}

func TestPoolSimulator_UpdateBalance(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name               string
		poolSimulator      PoolSimulator
		params             poolpkg.UpdateBalanceParams
		expectedFwReserves [4]*big.Int
		expectedSwapLimits map[string]*big.Int // New field to verify swap limits
	}{
		{
			name: "[USDC-USDT]",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", // USDC
							"0xdac17f958d2ee523a2206206994597c13d831ec7", // USDT
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped USDC
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped USDT
						},
						Reserves: []*big.Int{bignumber.NewBig("10000000000000"), bignumber.NewBig("10000000000000"), bignumber.One, bignumber.One},
					},
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: poolpkg.UpdateBalanceParams{
				SwapInfo: SwapInfo{
					IsWrapIn:    true,
					IsUnwrapOut: true,
					WTokenIn:    "0x18755d2cec785ab87680edb8e117615e4b005430",
					WTokenOut:   "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1",
				},
				SwapLimitBig: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
					"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"),
					"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"),
				}))),
				TokenAmountIn:  poolpkg.TokenAmount{Token: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", Amount: bignumber.NewBig("1000000")},
				TokenAmountOut: poolpkg.TokenAmount{Token: "0xdac17f958d2ee523a2206206994597c13d831ec7", Amount: bignumber.NewBig("995000")},
			},
			expectedFwReserves: [4]*big.Int{
				bignumber.NewBig("10000001000000"), // Initial + amountIn
				bignumber.NewBig("9999999005000"),  // Initial - amountOut
				bignumber.One,
				bignumber.One,
			},
			expectedSwapLimits: map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000001000000"), // Initial + amountIn
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("999999005000"),  // Initial - amountOut
			},
		},
		{
			name: "[wUSDC-wUSDT]",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", // USDC
							"0xdac17f958d2ee523a2206206994597c13d831ec7", // USDT
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped USDC
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped USDT
						},
						Reserves: []*big.Int{bignumber.NewBig("10000000000000"), bignumber.NewBig("10000000000000"), bignumber.One, bignumber.One},
					},
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: poolpkg.UpdateBalanceParams{
				SwapInfo: SwapInfo{
					IsWrapIn:    false,
					IsUnwrapOut: false,
					WTokenIn:    "0x18755d2cec785ab87680edb8e117615e4b005430",
					WTokenOut:   "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1",
				},
				SwapLimitBig: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
					"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"),
					"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"),
				}))),
				TokenAmountIn:  poolpkg.TokenAmount{Token: "0x18755d2cec785ab87680edb8e117615e4b005430", Amount: bignumber.NewBig("1000000")},
				TokenAmountOut: poolpkg.TokenAmount{Token: "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", Amount: bignumber.NewBig("995000")},
			},
			expectedFwReserves: [4]*big.Int{
				bignumber.NewBig("10000001000000"),
				bignumber.NewBig("9999999005000"),
				bignumber.One,
				bignumber.One,
			},
			expectedSwapLimits: map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"), // No changes
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"), // No changes
			},
		},
		{
			name: "[USDC-wUSDT]",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", // USDC
							"0xdac17f958d2ee523a2206206994597c13d831ec7", // USDT
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped USDC
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped USDT
						},
						Reserves: []*big.Int{bignumber.NewBig("10000000000000"), bignumber.NewBig("10000000000000"), bignumber.One, bignumber.One},
					},
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: poolpkg.UpdateBalanceParams{
				SwapInfo: SwapInfo{
					IsWrapIn:    true,
					IsUnwrapOut: false,
					WTokenIn:    "0x18755d2cec785ab87680edb8e117615e4b005430",
					WTokenOut:   "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1",
				},
				SwapLimitBig: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
					"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"),
					"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"),
				}))),
				TokenAmountIn:  poolpkg.TokenAmount{Token: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", Amount: bignumber.NewBig("1000000")},
				TokenAmountOut: poolpkg.TokenAmount{Token: "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", Amount: bignumber.NewBig("995000")},
			},
			expectedFwReserves: [4]*big.Int{
				bignumber.NewBig("10000001000000"),
				bignumber.NewBig("9999999005000"),
				bignumber.One,
				bignumber.One,
			},
			expectedSwapLimits: map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000001000000"), // Initial + amountIn
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"), // No changes
			},
		},
		{
			name: "[wUSDC-USDT]",
			poolSimulator: PoolSimulator{
				Pool: poolpkg.Pool{
					Info: poolpkg.PoolInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", // USDC
							"0xdac17f958d2ee523a2206206994597c13d831ec7", // USDT
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped USDC
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped USDT
						},
						Reserves: []*big.Int{bignumber.NewBig("10000000000000"), bignumber.NewBig("10000000000000"), bignumber.One, bignumber.One},
					},
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: poolpkg.UpdateBalanceParams{
				SwapInfo: SwapInfo{
					IsWrapIn:    false,
					IsUnwrapOut: true,
					WTokenIn:    "0x18755d2cec785ab87680edb8e117615e4b005430",
					WTokenOut:   "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1",
				},
				SwapLimitBig: poolpkg.AsSwapLimitBig(swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
					"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"),
					"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"),
				}))),
				TokenAmountIn:  poolpkg.TokenAmount{Token: "0x18755d2cec785ab87680edb8e117615e4b005430", Amount: bignumber.NewBig("1000000")},
				TokenAmountOut: poolpkg.TokenAmount{Token: "0xdac17f958d2ee523a2206206994597c13d831ec7", Amount: bignumber.NewBig("995000")},
			},
			expectedFwReserves: [4]*big.Int{
				bignumber.NewBig("10000001000000"),
				bignumber.NewBig("9999999005000"),
				bignumber.One,
				bignumber.One,
			},
			expectedSwapLimits: map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"), // No changes
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("999999005000"),  // Initial - amountOut
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.poolSimulator.UpdateBalance(tc.params)

			assert.Equal(t, 0, tc.poolSimulator.Info.Reserves[0].Cmp(tc.expectedFwReserves[0]))
			assert.Equal(t, 0, tc.poolSimulator.Info.Reserves[1].Cmp(tc.expectedFwReserves[1]))
			assert.Equal(t, 0, tc.poolSimulator.Info.Reserves[2].Cmp(tc.expectedFwReserves[2]))
			assert.Equal(t, 0, tc.poolSimulator.Info.Reserves[3].Cmp(tc.expectedFwReserves[3]))

			if len(tc.expectedSwapLimits) > 0 {
				inventory, ok := tc.params.SwapLimitBig.(interface {
					GetLimit(string) *big.Int
				})
				assert.True(t, ok)

				for token, expectedLimit := range tc.expectedSwapLimits {
					actualLimit := inventory.GetLimit(token)
					assert.Equal(t, 0, actualLimit.Cmp(expectedLimit),
						"Swap limit mismatch for token %s, expected: %s, got: %s",
						token, expectedLimit.String(), actualLimit.String())
				}
			}
		})
	}
}

func TestPoolSimulator_getAmountOut(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name              string
		poolSimulator     PoolSimulator
		reserveIn         *uint256.Int
		reserveOut        *uint256.Int
		amountIn          *uint256.Int
		expectedAmountOut *uint256.Int
	}{
		{
			name:              "it should return correct amountOut",
			poolSimulator:     PoolSimulator{fee: uint256.NewInt(3), feePrecision: uint256.NewInt(1000)},
			reserveIn:         number.NewUint256("10089138480746"),
			reserveOut:        number.NewUint256("10066716097576"),
			amountIn:          number.NewUint256("125224746"),
			expectedAmountOut: number.NewUint256("124570062"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			amountOut := tc.poolSimulator.getAmountOut(tc.amountIn, tc.reserveIn, tc.reserveOut)

			assert.Equal(t, 0, tc.expectedAmountOut.Cmp(amountOut))
		})
	}
}

func TestPoolSimulator_getAmountIn(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name             string
		poolSimulator    PoolSimulator
		reserveIn        *uint256.Int
		reserveOut       *uint256.Int
		amountOut        *uint256.Int
		expectedAmountIn *uint256.Int
		expectedErr      error
	}{
		{
			name:             "it should return correct amountIn",
			poolSimulator:    PoolSimulator{fee: uint256.NewInt(3), feePrecision: uint256.NewInt(1000)},
			reserveIn:        number.NewUint256("100000000"),
			reserveOut:       number.NewUint256("100000000000000000000"),
			amountOut:        number.NewUint256("20000000000000000000"),
			expectedAmountIn: number.NewUint256("25075226"),
			expectedErr:      nil,
		},
		{
			name:             "it should return correct ErrDSMathSubUnderflow error",
			poolSimulator:    PoolSimulator{fee: uint256.NewInt(3), feePrecision: uint256.NewInt(1000)},
			reserveIn:        number.NewUint256("1160689189059097452"),
			reserveOut:       number.NewUint256("1161607"),
			amountOut:        number.NewUint256("500000000"),
			expectedAmountIn: nil,
			expectedErr:      uniswapv2.ErrDSMathSubUnderflow,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			amountIn, err := tc.poolSimulator.getAmountIn(tc.amountOut, tc.reserveIn, tc.reserveOut)
			assert.ErrorIs(t, err, tc.expectedErr)

			if err == nil {
				fmt.Printf("amountIn: %s\n", amountIn.String())
				assert.Equal(t, 0, tc.expectedAmountIn.Cmp(amountIn))
			}
		})
	}
}

// The router backs a pool up with CloneState before each swap and restores the backup when the route is
// dropped, so a swap applied to a clone must leave the original's reserves where they were.
func TestPoolSimulator_CloneState(t *testing.T) {
	t.Parallel()
	original := &PoolSimulator{
		Pool: poolpkg.Pool{Info: poolpkg.PoolInfo{
			Tokens: []string{"0xt0", "0xt1", "0xw0", "0xw1"},
			Reserves: []*big.Int{bignumber.NewBig("10089138480746"), bignumber.NewBig("10066716097576"),
				big.NewInt(1), big.NewInt(1)},
		}},
		originalReserves: uniswapv2.ReserveData{
			Reserve0: bignumber.NewBig("10089138480746"),
			Reserve1: bignumber.NewBig("10066716097576"),
		},
		fee:          number.NewUint256("3"),
		feePrecision: number.NewUint256("1000"),
	}
	// A fresh inventory per swap: clones on other goroutines must not share or drain one.
	swap := func(t testing.TB, sim poolpkg.IPoolSimulator) {
		testutil.SwapOp(poolpkg.CalcAmountOutParams{
			TokenAmountIn: poolpkg.TokenAmount{Token: "0xt0", Amount: bignumber.NewBig("125224746")},
			TokenOut:      "0xt1",
			Limit:         pool.AsSwapLimitBig(swaplimit.NewInventory(DexType, swaplimit.ToU256Balances(original.CalculateLimit()))),
		})(t, sim)
	}
	testutil.TestCloneIsolation(t, original, map[string]testutil.CloneOp{"swap t0 to t1": swap})
}
