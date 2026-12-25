package rseth

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	testRsETH = "0xa1290d69c65a6fe4df752f95823fae25cb99e5a7" // rsETH
	testETHx  = "0xa35b1b31ce002fbf2058d22f30f95d405200a15b" // ETHx
)

func newTestPoolSimulator() *PoolSimulator {
	return &PoolSimulator{
		Sim: poolpkg.Sim{Info: poolpkg.SimInfo{
			Tokens: []string{testRsETH, testETHx},
		}},

		minAmountToDeposit:  big256.New("100000000000000"),
		totalDepositByAsset: map[string]*uint256.Int{testETHx: big256.New("802460400000000000000")},
		depositLimitByAsset: map[string]*uint256.Int{testETHx: big256.New("4197539600000000000000")},
		priceByAsset:        map[string]*uint256.Int{testETHx: big256.New("1015786347348446492")},
		rsETHPrice:          big256.New("1000000000000000000"),
	}
}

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
			// tx: 0x1509967c8aa688eb70d1c8d73a8cb71221e4f6b0a0648c7f2a7fd22062548236
			name:          "it should return correct amount",
			poolSimulator: newTestPoolSimulator(),
			param: testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{
					Amount: bignumber.NewBig("2756400000000000000"),
					Token:  testETHx,
				},
				TokenOut: testRsETH,
			},
			expectedAmountOut: bignumber.NewBig("2799913487831257910"),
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

func TestPoolSimulator_CalcAmountOut_InvalidTokenIn(t *testing.T) {
	t.Parallel()

	// At least minAmountToDeposit, so the amount check does not return before the asset lookups.
	amountIn := bignumber.NewBig("2756400000000000000")

	quote := func(t *testing.T, sim *PoolSimulator, tokenIn string) error {
		t.Helper()
		var err error
		require.NotPanics(t, func() {
			_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{Amount: amountIn, Token: tokenIn},
				TokenOut:      testRsETH,
			})
		})
		return err
	}

	t.Run("tokenIn is rsETH", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, quote(t, newTestPoolSimulator(), testRsETH), ErrInvalidTokenIn)
	})

	t.Run("tokenIn is unknown", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, quote(t, newTestPoolSimulator(), "0x000000000000000000000000000000000000dead"), ErrInvalidTokenIn)
	})

	missingEntryCases := []struct {
		name string
		drop func(*PoolSimulator)
	}{
		{"missing from totalDepositByAsset", func(sim *PoolSimulator) { delete(sim.totalDepositByAsset, testETHx) }},
		{"missing from depositLimitByAsset", func(sim *PoolSimulator) { delete(sim.depositLimitByAsset, testETHx) }},
		{"missing from priceByAsset", func(sim *PoolSimulator) { delete(sim.priceByAsset, testETHx) }},
	}
	for _, tc := range missingEntryCases {
		t.Run("pool token "+tc.name, func(t *testing.T) {
			t.Parallel()
			sim := newTestPoolSimulator()
			tc.drop(sim)
			require.ErrorIs(t, quote(t, sim, testETHx), ErrInvalidTokenIn)
		})
	}
}
