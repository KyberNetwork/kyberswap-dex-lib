package moonpot

import (
	"context"
	"math/big"
	"os"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

// TestTrack_Live reads the hook on Base for the MPOT/USDC pool (fee 10000, tick spacing 200).
func TestTrack_Live(t *testing.T) {
	t.Parallel()
	if os.Getenv("CI") != "" {
		t.Skip("Skipping testing in CI environment")
	}

	rpcClient := ethrpc.New("https://mainnet.base.org").
		SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))

	h := &Hook{Hook: &uniswapv4.BaseHook{}}
	_, err := h.Track(context.Background(), &uniswapv4.HookParam{
		RpcClient:   rpcClient,
		HookAddress: HookAddresses[0],
		Pool: &entity.Pool{
			Address: "0x5b0a271b12991ec5c9f27efffbb7edee5f2315942fd3805c845b87fad73c7043",
			Tokens: []*entity.PoolToken{
				{Address: "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"}, // USDC
				{Address: "0xdfaa88657046e7f5555336ae6bfcee2e73ff952e"}, // MPOT
			},
			StaticExtra: `{"0x0":[false,false],"fee":10000,"tS":200,` +
				`"hooks":"0x509d1b21fc8d331f1bd4c2e1e39854e0e59b80cc"}`,
		},
	})
	require.NoError(t, err)

	require.True(t, h.Tracked)
	require.Equal(t, uint64(30), h.FeeBps)
	require.False(t, h.TokenIsCurrency0)
	// MPOT is currency1, so the sqrt price counts MPOT per USDC. The sell limit, where the pool still pays
	// the floor after both fees (about 1.3% above the floor in USDC), is therefore a little under
	// floorSqrtPriceX96.
	var floor *big.Int
	_, err = rpcClient.NewRequest().AddCall(&ethrpc.Call{
		ABI: MoonpotHookABI, Target: HookAddresses[0].Hex(), Method: "floorSqrtPriceX96",
	}, []any{&floor}).Call()
	require.NoError(t, err)
	require.Equal(t, -1, h.SellLimit.ToBig().Cmp(floor), "sell limit %s, floor %s", h.SellLimit, floor)
	lowest := new(big.Int).Div(new(big.Int).Mul(floor, big.NewInt(98)), big.NewInt(100))
	require.Equal(t, 1, h.SellLimit.ToBig().Cmp(lowest), "sell limit %s, floor %s", h.SellLimit, floor)
}
