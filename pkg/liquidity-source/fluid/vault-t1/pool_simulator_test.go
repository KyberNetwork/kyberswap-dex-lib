package vaultT1

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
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
			name: "it should return correct amount",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x40D9b8417E6E1DcD358f04E3328bCEd061018A82",
					Exchange:    "fluid-vault-t1",
					Type:        "fluid-vault-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xCd5fE23C85820F7B72D0926FC9b05b43E359b7ee"},
					Reserves:    []uint256.Int{*uint256.MustFromDecimal("86232802856618560"), *uint256.MustFromDecimal("97976286699627227")},
					BlockNumber: 20812089,
				}},
				Ratio: uint256.MustFromDecimal("1136183487651849280183370224"),
			},
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("10000000000000000"), // 0.01 wstETH
					Token:  "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
				},
				TokenOut: "0xCd5fE23C85820F7B72D0926FC9b05b43E359b7ee",
			},
			expectedAmountOut: bignumber.NewBig("11361834876518492"),
		},
		{
			name: "it should return error when amount out exceeds reserves",
			poolSimulator: &PoolSimulator{
				Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
					Address:     "0x40D9b8417E6E1DcD358f04E3328bCEd061018A82",
					Exchange:    "fluid-vault-t1",
					Type:        "fluid-vault-t1",
					Tokens:      []string{"0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0", "0xCd5fE23C85820F7B72D0926FC9b05b43E359b7ee"},
					Reserves:    []uint256.Int{*uint256.MustFromDecimal("86232802856618560"), *uint256.MustFromDecimal("97976286699627227")},
					BlockNumber: 20812089,
				}},
				Ratio: uint256.MustFromDecimal("1136183487651849280183370224"),
			},
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("500000000000000000"), // 0.5 wstETH
					Token:  "0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0",
				},
				TokenOut: "0xCd5fE23C85820F7B72D0926FC9b05b43E359b7ee",
			},
			expectedError: ErrInsufficientReserve, // Expect error due to insufficient reserves
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := testutil.LegacySim{IPoolSim: tc.poolSimulator}.CalcAmountOut(tc.param)

			if tc.expectedError != nil {
				assert.ErrorIs(t, err, tc.expectedError)
			}

			if tc.expectedAmountOut != nil {
				assert.Zero(t, tc.expectedAmountOut.Cmp(result.TokenAmountOut.Amount))
			}
		})
	}
}
