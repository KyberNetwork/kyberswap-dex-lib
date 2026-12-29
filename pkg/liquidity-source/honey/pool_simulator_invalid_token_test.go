package honey

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Tokens list one asset (0x...beef) that is not in registeredAssets.
const invalidTokenPool = `{
  "address": "0xa4afef880f5ce1f63c9fb48f661e27f8b4216401",
  "exchange": "` + valueobject.ExchangeHoney + `",
  "type": "honey",
  "reserves": ["0", "1000000000000000000000", "1000000000000000000000", "1000000000000000000000"],
  "tokens": [
    {"address": "0xfcbd14dc51f0a4d49d5e53c2e0950e0bc26d0dce", "swappable": true},
    {"address": "0x1dde6194ff2790c77f8f032e39dbd0a7b0d9fcae", "swappable": true},
    {"address": "0xd6d8fd8ac7c04eb7c7d9a4b6bd8ffad2c4f7d6e7", "swappable": true},
    {"address": "0x000000000000000000000000000000000000beef", "swappable": true}
  ],
  "extra": "{\"registeredAssets\":[\"0x1dde6194ff2790c77f8f032e39dbd0a7b0d9fcae\",\"0xd6d8fd8ac7c04eb7c7d9a4b6bd8ffad2c4f7d6e7\"],\"isBasketEnabledMint\":false,\"isBasketEnabledRedeem\":false,\"forceBasketMode\":false,\"isPegged\":[true,true],\"isBadCollateral\":[false,false],\"mintRates\":[\"1000000000000000000\",\"1000000000000000000\"],\"redeemRates\":[\"1000000000000000000\",\"1000000000000000000\"],\"vaultsDecimals\":[18,18],\"vaultsMaxRedeems\":[\"1000000000000000000000000\",\"1000000000000000000000000\"],\"assetsDecimals\":[18,18],\"polFeeCollectorFeeRate\":\"100000000000000000\"}",
  "blockNumber": 100
}`

func TestPoolSimulator_CalcAmountOut_InvalidTokensRejected(t *testing.T) {
	t.Parallel()

	const (
		honey  = "0xfcbd14dc51f0a4d49d5e53c2e0950e0bc26d0dce"
		ibBGT  = "0x1dde6194ff2790c77f8f032e39dbd0a7b0d9fcae"
		unregi = "0x000000000000000000000000000000000000beef"
	)

	testCases := []struct {
		name     string
		mutate   func(p *PoolSimulator)
		tokenIn  string
		tokenOut string
		wantErr  error
	}{
		{name: "honey to itself", tokenIn: honey, tokenOut: honey, wantErr: ErrInvalidToken},
		{name: "asset to itself", tokenIn: ibBGT, tokenOut: ibBGT, wantErr: ErrInvalidToken},
		{name: "asset not registered", tokenIn: unregi, tokenOut: honey, wantErr: ErrInvalidToken},
		{
			name:     "redeem with no max redeem tracked",
			mutate:   func(p *PoolSimulator) { p.vaultsMaxRedeems = nil },
			tokenIn:  honey,
			tokenOut: ibBGT,
			wantErr:  ErrMaxRedeemAmountExceeded,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var entityPool entity.Pool
			require.NoError(t, json.Unmarshal([]byte(invalidTokenPool), &entityPool))
			sim, err := NewPoolSimulator(entityPool)
			require.NoError(t, err)
			if tc.mutate != nil {
				tc.mutate(sim)
			}

			var res *testutil.CalcAmountOutResult
			var quoteErr error
			require.NotPanics(t, func() {
				res, quoteErr = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: big.NewInt(1000000000000000000)},
					TokenOut:      tc.tokenOut,
				})
			})
			require.Nil(t, res)
			require.ErrorIs(t, quoteErr, tc.wantErr)
		})
	}
}
