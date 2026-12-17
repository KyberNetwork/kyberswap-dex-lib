package synthetix

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

func TestPool_CalcAmountOut_InvalidSourceTokenRejected(t *testing.T) {
	t.Parallel()

	const (
		sUSDKey  = "0x7355534400000000000000000000000000000000000000000000000000000000"
		sUSD     = "0x57ab1ec28d129707052df4df418d58a2d46d5f51"
		noSupply = "0x0f83287ff768d1c1e17a42f44d644d7f22e8ee1d"
	)
	supply := big.NewInt(1000000000000000000)

	testCases := []struct {
		name    string
		tokenIn string
	}{
		{name: "token missing from CurrencyKeyBySynth", tokenIn: "0x000000000000000000000000000000000000dead"},
		{name: "currency key with nil total supply", tokenIn: noSupply},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			p := &PoolSimulator{
				Info:             pool.PoolInfo{Tokens: []string{sUSD, noSupply}},
				poolStateVersion: PoolStateVersionNormal,
				poolState: &PoolState{
					CurrencyKeyBySynth: map[common.Address]string{
						common.HexToAddress(sUSD):     sUSDKey,
						common.HexToAddress(noSupply): "0x7343484600000000000000000000000000000000000000000000000000000000",
					},
					SynthsTotalSupply: map[string]*big.Int{sUSDKey: supply},
				},
			}

			var res *pool.CalcAmountOutResult
			var err error
			require.NotPanics(t, func() {
				res, err = p.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: big.NewInt(1000)},
					TokenOut:      sUSD,
					Limit:         pool.AsSwapLimitBig(swaplimit.NewInventory(DexTypeSynthetix, nil)),
				})
			})
			require.Nil(t, res)
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
}
