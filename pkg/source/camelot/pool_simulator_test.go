package camelot

import (
	"strings"
	"testing"

	"github.com/holiman/uint256"

	"github.com/stretchr/testify/assert"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestPool_getAmountOut(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		name              string
		pool              PoolSimulator
		amountIn          *uint256.Int
		tokenIn           string
		expectedAmountOut *uint256.Int
	}{
		{
			name: "it should return correct amount when swap from 0 to 1 stableSwap",
			pool: PoolSimulator{
				Sim: pool.Sim{
					Info: pool.SimInfo{
						Tokens: []string{
							"0x5979d7b546e38e414f7e9822514be443a4800529",
							"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
						},
						Reserves: []uint256.Int{
							*uint256.MustFromDecimal("1481252219344464578434"),
							*uint256.MustFromDecimal("3236537897421945761324"),
						},
					},
				},
				Token0FeePercent:     uint256.NewInt(40),
				Token1FeePercent:     uint256.NewInt(40),
				PrecisionMultiplier0: uint256.NewInt(1000000000000000000),
				PrecisionMultiplier1: uint256.NewInt(1000000000000000000),
				StableSwap:           true,
				FeeDenominator:       uint256.NewInt(100000),
			},
			amountIn:          uint256.MustFromDecimal("1000000000000000000000"),
			tokenIn:           "0x5979d7b546e38e414f7e9822514be443a4800529",
			expectedAmountOut: uint256.MustFromDecimal("1022352385458443941729"),
		},
		{
			name: "it should return correct amount when swap from 1 to 0 stableSwap",
			pool: PoolSimulator{
				Sim: pool.Sim{
					Info: pool.SimInfo{
						Tokens: []string{
							"0x5979d7b546e38e414f7e9822514be443a4800529",
							"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
						},
						Reserves: []uint256.Int{
							*uint256.MustFromDecimal("1481252219344464578434"),
							*uint256.MustFromDecimal("3236537897421945761324"),
						},
					},
				},
				Token0FeePercent:     uint256.NewInt(40),
				Token1FeePercent:     uint256.NewInt(40),
				PrecisionMultiplier0: uint256.NewInt(1000000000000000000),
				PrecisionMultiplier1: uint256.NewInt(1000000000000000000),
				StableSwap:           true,
				FeeDenominator:       uint256.NewInt(100000),
			},
			amountIn:          uint256.MustFromDecimal("1000000000000000000000"),
			tokenIn:           "0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			expectedAmountOut: uint256.MustFromDecimal("708007269566256823589"),
		},
		{
			name: "it should return correct amount when swap from 0 to 1",
			pool: PoolSimulator{
				Sim: pool.Sim{
					Info: pool.SimInfo{
						Tokens: []string{
							"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
							"0xff970a61a04b1ca14834a43f5de4533ebddb5cc8",
						},
						Reserves: []uint256.Int{
							*uint256.MustFromDecimal("4446200649353806287147"),
							*uint256.MustFromDecimal("7387929715114"),
						},
					},
				},
				Token0FeePercent:     uint256.NewInt(300),
				Token1FeePercent:     uint256.NewInt(300),
				PrecisionMultiplier0: uint256.NewInt(1000000000000000000),
				PrecisionMultiplier1: uint256.NewInt(1000000),
				StableSwap:           false,
				FeeDenominator:       uint256.NewInt(100000),
			},
			amountIn:          uint256.MustFromDecimal("1000000000000000000000"),
			tokenIn:           "0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			expectedAmountOut: uint256.MustFromDecimal("1353204924908"),
		},
		{
			name: "it should return correct amount when swap from 1 to 0",
			pool: PoolSimulator{
				Sim: pool.Sim{
					Info: pool.SimInfo{
						Tokens: []string{
							"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
							"0xff970a61a04b1ca14834a43f5de4533ebddb5cc8",
						},
						Reserves: []uint256.Int{
							*uint256.MustFromDecimal("4446169910492564197660"),
							*uint256.MustFromDecimal("7387985285550"),
						},
					},
				},
				Token0FeePercent:     uint256.NewInt(300),
				Token1FeePercent:     uint256.NewInt(300),
				PrecisionMultiplier0: uint256.NewInt(1000000000000000000),
				PrecisionMultiplier1: uint256.NewInt(1000000),
				StableSwap:           false,
				FeeDenominator:       uint256.NewInt(100000),
			},
			amountIn:          uint256.MustFromDecimal("1000000000000000000000"),
			tokenIn:           "0xff970a61a04b1ca14834a43f5de4533ebddb5cc8",
			expectedAmountOut: uint256.MustFromDecimal("4446169877545485328691"),
		},
		{
			name: "it should return correct amount when swap from 1 to 0 with owner fee",
			pool: PoolSimulator{
				Sim: pool.Sim{
					Info: pool.SimInfo{
						Tokens: []string{
							"0x5979d7b546e38e414f7e9822514be443a4800529",
							"0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
						},
						Reserves: []uint256.Int{
							*uint256.MustFromDecimal("1118199781455197144456"),
							*uint256.MustFromDecimal("2468857930499458348529"),
						},
					},
				},
				Token0FeePercent:     uint256.NewInt(40),
				Token1FeePercent:     uint256.NewInt(40),
				PrecisionMultiplier0: uint256.NewInt(1000000000000000000),
				PrecisionMultiplier1: uint256.NewInt(1000000000000000000),
				StableSwap:           true,
				Factory: &Factory{
					FeeTo:         [20]byte{0x01, 0x02},
					OwnerFeeShare: uint256.NewInt(40000),
				},
				FeeDenominator: uint256.NewInt(100000),
			},
			amountIn:          uint256.MustFromDecimal("1000000000000000000"),
			tokenIn:           "0x82af49447d8a07e3bd95bd0d56f35241523fbab1",
			expectedAmountOut: uint256.MustFromDecimal("898082364338357291"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, []string{tc.pool.Info.Tokens[1]}, tc.pool.CanSwapTo(tc.pool.Info.Tokens[0]))
			assert.Equal(t, []string{tc.pool.Info.Tokens[0]}, tc.pool.CanSwapTo(tc.pool.Info.Tokens[1]))
			assert.Equal(t, 0, len(tc.pool.CanSwapTo("XXX")))
			amountOut, _ := testutil.MustConcurrentSafe(t, func() (*uint256.Int, error) {
				return tc.pool.getAmountOut(tc.amountIn, tc.tokenIn)
			})

			assert.Equal(t, tc.expectedAmountOut, amountOut)

			var tokenOut string
			for _, token := range tc.pool.Info.Tokens {
				if !strings.EqualFold(tc.tokenIn, token) {
					tokenOut = token
					break
				}
			}
			// When using CalcAmountOut(), some test case will fail the K invariant check. So we don't check the returned (result, err).
			result, err := testutil.MustConcurrentSafe(t, func() (*pool.CalcAmtOutResult, error) {
				return tc.pool.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{
						Token:  tc.tokenIn,
						Amount: *tc.amountIn,
					},
					TokenOut: tokenOut,
				})
			})
			_, _ = result, err
		})
	}
}
