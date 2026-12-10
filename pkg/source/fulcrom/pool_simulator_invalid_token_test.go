package fulcrom

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

func TestCalcAmountOut_UnknownTokenRejected(t *testing.T) {
	t.Parallel()

	const (
		known   = "0xc21223249ca28397b4b6541dffaecc539bff0c59"
		unknown = "0x000000000000000000000000000000000000dead"
	)
	p := &PoolSimulator{vault: &Vault{
		IsSwapEnabled: true,
		PriceFeed: &VaultPriceFeed{
			MinPrices: map[string]*big.Int{known: bignumber.NewBig10("1000000000000000000000000000000")},
			MaxPrices: map[string]*big.Int{known: bignumber.NewBig10("1000000000000000000000000000000")},
		},
	}}

	for _, tc := range []struct{ tokenIn, tokenOut string }{
		{unknown, known},
		{known, unknown},
	} {
		var res *pool.CalcAmountOutResult
		var err error
		require.NotPanics(t, func() {
			res, err = p.CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: big.NewInt(1000000)},
				TokenOut:      tc.tokenOut,
			})
		})
		require.Nil(t, res)
		require.ErrorIs(t, err, ErrVaultPriceFeedCouldNotFetchPrice)
	}
}
