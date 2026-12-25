package overnightusdp

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name              string
		poolSimulator     *PoolSimulator
		param             testutil.CalcAmountOutParams
		expectedAmountOut *big.Int
		expectedError     error
	}{
		{
			name: "BSC : Mint USD+ from USDC",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Tokens: []string{
						"0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d",
						"0xe80772eaf6e2e18b651f160bc9158b2a5cafca65",
					},
					Reserves: []uint256.Int{
						*big256.New(defaultReserves),
						*big256.New(defaultReserves),
					},
				}},
				isPaused:        false,
				buyFee:          big256.U10,
				redeemFee:       big256.U10,
				usdPlusDecimals: 6,
				assetDecimals:   18,
			},
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("1000000000000000000"),
					Token:  "0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d",
				},
				TokenOut: "0xe80772eaf6e2e18b651f160bc9158b2a5cafca65",
			},
			expectedAmountOut: bignumber.NewBig("999900"),
		},
		{
			name: "Base : Mint USD+ from USDC",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Tokens: []string{
						"0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913",
						"0xB79DD08EA68A908A97220C76d19A6aA9cBDE4376",
					},
					Reserves: []uint256.Int{
						*big256.New(defaultReserves),
						*big256.New(defaultReserves),
					},
				}},
				isPaused:        false,
				buyFee:          big256.U10,
				redeemFee:       big256.U10,
				usdPlusDecimals: 6,
				assetDecimals:   6,
			},
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("1000000"),
					Token:  "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913",
				},
				TokenOut: "0xB79DD08EA68A908A97220C76d19A6aA9cBDE4376",
			},
			expectedAmountOut: bignumber.NewBig("999900"),
		},
		{
			name: "Redeem USDC from USD+",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Tokens: []string{
						"0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913",
						"0xB79DD08EA68A908A97220C76d19A6aA9cBDE4376",
					},
					Reserves: []uint256.Int{
						*big256.New(defaultReserves),
						*big256.New(defaultReserves),
					},
				}},
				isPaused:        false,
				buyFee:          big256.U10,
				redeemFee:       big256.U10,
				usdPlusDecimals: 6,
				assetDecimals:   6,
			},
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("1000000000"),
					Token:  "0xB79DD08EA68A908A97220C76d19A6aA9cBDE4376",
				},
				TokenOut: "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913",
			},
			expectedAmountOut: bignumber.NewBig("999900000"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := testutil.LegacySim{IPoolSim: tc.poolSimulator}.CalcAmountOut(tc.param)

			if tc.expectedError != nil {
				assert.ErrorIs(t, err, tc.expectedError)
			}

			if tc.expectedAmountOut != nil {
				assert.Equal(t, tc.expectedAmountOut, result.TokenAmountOut.Amount)
			}
		})
	}
}
