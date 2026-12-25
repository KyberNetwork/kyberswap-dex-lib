package ringswap

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name              string
		poolSimulator     PoolSimulator
		swapLimit         poolpkg.SwapLimit
		tokenAmountIn     poolpkg.TokenAmount
		tokenOut          string
		expectedAmountOut *big.Int
		expectedError     error
	}{
		{
			name: "[swap0to1] it should return correct amountOut and fee",
			poolSimulator: PoolSimulator{
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
						Reserves: []uint256.Int{*uint256.MustFromDecimal("10089138480746"), *uint256.MustFromDecimal("10066716097576"), *big256.U1, *big256.U1},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("10089138480746"),
					Reserve1: uint256.MustFromDecimal("10066716097576"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("10089138480746"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("10066716097576"),
			})),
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address: "0x576cea6d4461fcb3a9d43e922c9b54c0f791599a",
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
						Reserves: []uint256.Int{*uint256.MustFromDecimal("70361282326226590645832"), *uint256.MustFromDecimal("54150601005"), *big256.U1, *big256.U1},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("70361282326226590645832"),
					Reserve1: uint256.MustFromDecimal("54150601005"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("54150601005"),
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("70361282326226590645832"),
			})),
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []uint256.Int{*uint256.MustFromDecimal("5000000000"), *uint256.MustFromDecimal("3000000000"), *big256.U1, *big256.U1},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("5000000000"),
					Reserve1: uint256.MustFromDecimal("3000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("3000000000"),
			})),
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []uint256.Int{*uint256.MustFromDecimal("5000000000"), *uint256.MustFromDecimal("3000000000"), *big256.U1, *big256.U1},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("5000000000"),
					Reserve1: uint256.MustFromDecimal("3000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("3000000000"),
			})),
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []uint256.Int{*uint256.MustFromDecimal("5000000000"), *uint256.MustFromDecimal("3000000000"), *big256.U1, *big256.U1},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("5000000000"),
					Reserve1: uint256.MustFromDecimal("3000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("3000000000"),
			})),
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []uint256.Int{*uint256.MustFromDecimal("5000000000"), *uint256.MustFromDecimal("3000000000"), *big256.U1, *big256.U1},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("5000000000"),
					Reserve1: uint256.MustFromDecimal("3000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("3000000000"),
			})),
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []uint256.Int{*uint256.MustFromDecimal("5000000000"), *uint256.MustFromDecimal("3000000000"), *big256.U1, *big256.U1},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("5000000000"),
					Reserve1: uint256.MustFromDecimal("1000000"), // smaller than expected amountOut (1195923)
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("5000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000"),
			})),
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
			result, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
				return testutil.CalcAmountOutNative(&tc.poolSimulator, tc.tokenAmountIn, tc.tokenOut, tc.swapLimit)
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
		swapLimit        poolpkg.SwapLimit
		tokenAmountOut   poolpkg.TokenAmount
		tokenIn          string
		expectedAmountIn *big.Int
		expectedError    error
	}{
		{
			name: "[swap0to1] it should return correct amountIn and fee",
			poolSimulator: PoolSimulator{
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
							"0xdac17f958d2ee523a2206206994597c13d831ec7",
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
						Reserves: []uint256.Int{*uint256.MustFromDecimal("100000000"), *uint256.MustFromDecimal("100000000"), *big256.U1, *big256.U1},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("100000000"),
					Reserve1: uint256.MustFromDecimal("100000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("100000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("100000000"),
			})),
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address: "0x576cea6d4461fcb3a9d43e922c9b54c0f791599a",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
							"0xdac17f958d2ee523a2206206994597c13d831ec7",
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
						Reserves: []uint256.Int{*uint256.MustFromDecimal("100000000000000000000"), *uint256.MustFromDecimal("100000000000000000000"), *big256.U1, *big256.U1},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("100000000000000000000"),
					Reserve1: uint256.MustFromDecimal("100000000000000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("100000000000000000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("100000000000000000000"),
			})),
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address:  "0x1234567890abcdef1234567890abcdef12345678",
						Reserves: []uint256.Int{*uint256.MustFromDecimal("5000000000"), *uint256.MustFromDecimal("3000000000"), *big256.U1, *big256.U1},
						Tokens: []string{
							"0x25f233c3e3676f9e900a89644a3fe5404d643c84", // Original token 0
							"0x4300000000000000000000000000000000000004", // Original token 1
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped token 0
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped token 1
						},
					},
				},
				originalReserves: uniswapv2.ReserveData{
					Reserve0: uint256.MustFromDecimal("1000000"), // smaller than expected amountOut (2000000)
					Reserve1: uint256.MustFromDecimal("5000000000"),
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			swapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
				"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000"),
				"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("5000000000"),
			})),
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
			result, err := tc.poolSimulator.CalcAmtIn(poolpkg.CalcAmtInParams{
				TokenAmountOut: poolpkg.TokenAmt{Token: tc.tokenAmountOut.Token,
					Amount: *uint256.MustFromBig(tc.tokenAmountOut.Amount)},
				TokenIn: tc.tokenIn,
				Limit:   tc.swapLimit,
			})

			if tc.expectedError != nil {
				assert.ErrorIs(t, tc.expectedError, err)
			} else {
				assert.Equal(t, tc.expectedAmountIn, result.TokenAmountIn.Amount.ToBig())
			}
		})
	}
}

func TestPoolSimulator_UpdateBalance(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name               string
		poolSimulator      PoolSimulator
		params             poolpkg.UpdateStateParams
		expectedFwReserves [4]*big.Int
		expectedSwapLimits map[string]*big.Int // New field to verify swap limits
	}{
		{
			name: "[USDC-USDT]",
			poolSimulator: PoolSimulator{
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", // USDC
							"0xdac17f958d2ee523a2206206994597c13d831ec7", // USDT
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped USDC
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped USDT
						},
						Reserves: []uint256.Int{*uint256.MustFromDecimal("10000000000000"), *uint256.MustFromDecimal("10000000000000"), *big256.U1, *big256.U1},
					},
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: poolpkg.UpdateStateParams{
				SwapInfo: SwapInfo{
					IsWrapIn:    true,
					IsUnwrapOut: true,
					WTokenIn:    "0x18755d2cec785ab87680edb8e117615e4b005430",
					WTokenOut:   "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1",
				},
				SwapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
					"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"),
					"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"),
				})),
				TokenAmountIn:  poolpkg.TokenAmt{Token: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", Amount: *uint256.MustFromDecimal("1000000")},
				TokenAmountOut: poolpkg.TokenAmt{Token: "0xdac17f958d2ee523a2206206994597c13d831ec7", Amount: *uint256.MustFromDecimal("995000")},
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", // USDC
							"0xdac17f958d2ee523a2206206994597c13d831ec7", // USDT
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped USDC
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped USDT
						},
						Reserves: []uint256.Int{*uint256.MustFromDecimal("10000000000000"), *uint256.MustFromDecimal("10000000000000"), *big256.U1, *big256.U1},
					},
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: poolpkg.UpdateStateParams{
				SwapInfo: SwapInfo{
					IsWrapIn:    false,
					IsUnwrapOut: false,
					WTokenIn:    "0x18755d2cec785ab87680edb8e117615e4b005430",
					WTokenOut:   "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1",
				},
				SwapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
					"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"),
					"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"),
				})),
				TokenAmountIn:  poolpkg.TokenAmt{Token: "0x18755d2cec785ab87680edb8e117615e4b005430", Amount: *uint256.MustFromDecimal("1000000")},
				TokenAmountOut: poolpkg.TokenAmt{Token: "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", Amount: *uint256.MustFromDecimal("995000")},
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", // USDC
							"0xdac17f958d2ee523a2206206994597c13d831ec7", // USDT
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped USDC
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped USDT
						},
						Reserves: []uint256.Int{*uint256.MustFromDecimal("10000000000000"), *uint256.MustFromDecimal("10000000000000"), *big256.U1, *big256.U1},
					},
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: poolpkg.UpdateStateParams{
				SwapInfo: SwapInfo{
					IsWrapIn:    true,
					IsUnwrapOut: false,
					WTokenIn:    "0x18755d2cec785ab87680edb8e117615e4b005430",
					WTokenOut:   "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1",
				},
				SwapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
					"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"),
					"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"),
				})),
				TokenAmountIn:  poolpkg.TokenAmt{Token: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", Amount: *uint256.MustFromDecimal("1000000")},
				TokenAmountOut: poolpkg.TokenAmt{Token: "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", Amount: *uint256.MustFromDecimal("995000")},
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
				Sim: poolpkg.Sim{
					Info: poolpkg.SimInfo{
						Address: "0x3041cbd36888becc7bbcbc0045e3b1f144466f5f",
						Tokens: []string{
							"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", // USDC
							"0xdac17f958d2ee523a2206206994597c13d831ec7", // USDT
							"0x18755d2cec785ab87680edb8e117615e4b005430", // Wrapped USDC
							"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1", // Wrapped USDT
						},
						Reserves: []uint256.Int{*uint256.MustFromDecimal("10000000000000"), *uint256.MustFromDecimal("10000000000000"), *big256.U1, *big256.U1},
					},
				},
				fee:          number.NewUint256("3"),
				feePrecision: number.NewUint256("1000"),
			},
			params: poolpkg.UpdateStateParams{
				SwapInfo: SwapInfo{
					IsWrapIn:    false,
					IsUnwrapOut: true,
					WTokenIn:    "0x18755d2cec785ab87680edb8e117615e4b005430",
					WTokenOut:   "0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1",
				},
				SwapLimit: swaplimit.NewInventory("ringswap", swaplimit.ToU256Balances(map[string]*big.Int{
					"0x18755d2cec785ab87680edb8e117615e4b005430": bignumber.NewBig("1000000000000"),
					"0x66714db8f3397c767d0a602458b5b4e3c0fe7dd1": bignumber.NewBig("1000000000000"),
				})),
				TokenAmountIn:  poolpkg.TokenAmt{Token: "0x18755d2cec785ab87680edb8e117615e4b005430", Amount: *uint256.MustFromDecimal("1000000")},
				TokenAmountOut: poolpkg.TokenAmt{Token: "0xdac17f958d2ee523a2206206994597c13d831ec7", Amount: *uint256.MustFromDecimal("995000")},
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
			tc.poolSimulator.UpdateState(tc.params)

			assert.Equal(t, 0, tc.poolSimulator.Info.Reserves[0].ToBig().Cmp(tc.expectedFwReserves[0]))
			assert.Equal(t, 0, tc.poolSimulator.Info.Reserves[1].ToBig().Cmp(tc.expectedFwReserves[1]))
			assert.Equal(t, 0, tc.poolSimulator.Info.Reserves[2].ToBig().Cmp(tc.expectedFwReserves[2]))
			assert.Equal(t, 0, tc.poolSimulator.Info.Reserves[3].ToBig().Cmp(tc.expectedFwReserves[3]))

			if len(tc.expectedSwapLimits) > 0 {
				inventory, ok := tc.params.SwapLimit.(interface {
					GetLimit(string) *uint256.Int
				})
				assert.True(t, ok)

				for token, expectedLimit := range tc.expectedSwapLimits {
					actualLimit := inventory.GetLimit(token)
					assert.Equal(t, 0, actualLimit.ToBig().Cmp(expectedLimit),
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
		Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
			Tokens:   []string{"0xt0", "0xt1", "0xw0", "0xw1"},
			Reserves: []uint256.Int{*uint256.MustFromDecimal("10089138480746"), *uint256.MustFromDecimal("10066716097576"), *big256.U1, *big256.U1},
		}},
		originalReserves: uniswapv2.ReserveData{
			Reserve0: uint256.MustFromDecimal("10089138480746"),
			Reserve1: uint256.MustFromDecimal("10066716097576"),
		},
		fee:          number.NewUint256("3"),
		feePrecision: number.NewUint256("1000"),
	}
	// A fresh inventory per swap: clones on other goroutines must not share or drain one.
	swap := func(t testing.TB, sim poolpkg.IPoolSim) {
		limit := swaplimit.NewInventory(DexType, original.CalcLimit())
		in := poolpkg.TokenAmt{Token: "0xt0", Amount: *uint256.NewInt(125224746)}
		res, err := sim.CalcAmtOut(poolpkg.CalcAmtOutParams{TokenAmountIn: in, TokenOut: "0xt1", Limit: limit})
		if err != nil {
			t.Error(err)
			return
		}
		sim.UpdateState(poolpkg.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut,
			SwapInfo: res.SwapInfo, SwapLimit: limit})
	}
	testutil.TestCloneIsolationU256(t, original, map[string]testutil.CloneOpU256{"swap t0 to t1": swap})
}
