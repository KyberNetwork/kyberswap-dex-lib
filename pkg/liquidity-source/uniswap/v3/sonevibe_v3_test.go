package uniswapv3

import (
	"context"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	sonevibeBSCFactory     = "0xE8F28c9702526A309EF7B74c3B9d7579861b5fe0"
	sonevibeBSCPoolDAIUSDT = "0xAD50044196b6c412Cf73070bD987b71dd2a88b16" // DAI/USDT 0.005% (fee=50)
	sonevibeBSCPoolETHUSDT = "0x60fD05b76425779c134EF7e2A9A8695D957a102e" // ETH/USDT 0.05% (fee=500)
	bscDAI                 = "0x1AF3F329e8BE154074D8769D1FFa4eE058B1DBc3"
	bscETH                 = "0x2170Ed0880ac9A755fd29B2688956BD959F933F8"
	bscUSDT                = "0x55d398326f99059fF775485246999027B3197955"
)

func TestSoneVibeV3_DecodePoolCreated(t *testing.T) {
	t.Parallel()

	cfg := &Config{
		ChainID: valueobject.ChainIDBSC,
		DexID:   string(valueobject.ExchangeSoneVibeV3),
	}
	factory := NewPoolFactory(cfg)

	// Standard Uniswap V3 PoolCreated(token0, token1, fee, tickSpacing, pool)
	data := make([]byte, 64)
	copy(data[0:32], word(1).Bytes())
	copy(data[32:64], addrWord(common.HexToAddress(sonevibeBSCPoolDAIUSDT)).Bytes())

	ev := ethtypes.Log{
		Address: common.HexToAddress(sonevibeBSCFactory),
		Topics: []common.Hash{
			poolCreatedEventIDWithFee,
			addrWord(common.HexToAddress(bscDAI)),
			addrWord(common.HexToAddress(bscUSDT)),
			word(50),
		},
		Data:        data,
		BlockNumber: 75000000,
	}

	require.True(t, factory.IsEventSupported(ev.Topics[0]))
	p, err := factory.DecodePoolCreated(ev)
	require.NoError(t, err)
	require.Equal(t, strings.ToLower(sonevibeBSCPoolDAIUSDT), strings.ToLower(p.Address))
	require.Equal(t, string(valueobject.ExchangeSoneVibeV3), p.Exchange)
	require.Equal(t, DexTypeUniswapV3, p.Type)
	require.Len(t, p.Tokens, 2)
	require.Equal(t, strings.ToLower(bscDAI), strings.ToLower(p.Tokens[0].Address))
	require.Equal(t, strings.ToLower(bscUSDT), strings.ToLower(p.Tokens[1].Address))
}

func TestSoneVibeV3_BSC_OnChain_TrackAndSimulate(t *testing.T) {
	if testing.Short() || os.Getenv("CI") != "" {
		t.Skip("skipping live BSC RPC test in short/CI mode")
	}

	rpcClient := ethrpc.New("https://bsc-dataseed.binance.org/")
	rpcClient.SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))

	cfg := &Config{
		ChainID:    valueobject.ChainIDBSC,
		DexID:      string(valueobject.ExchangeSoneVibeV3),
		LensConfig: ephemeral.LensConfig{UseLens: true},
	}
	tracker, err := NewTracker(cfg, rpcClient, nil)
	require.NoError(t, err)

	cases := []struct {
		name     string
		poolAddr string
		token0   string
		token1   string
		amountIn string // 10 USDT (18 decimals on BSC)
	}{
		{"DAI/USDT 0.005%", sonevibeBSCPoolDAIUSDT, bscDAI, bscUSDT, "10000000000000000000"},
		{"ETH/USDT 0.05%", sonevibeBSCPoolETHUSDT, bscETH, bscUSDT, "10000000000000000000"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			initPool := entity.Pool{
				Address:  strings.ToLower(tc.poolAddr),
				Exchange: string(valueobject.ExchangeSoneVibeV3),
				Type:     DexTypeUniswapV3,
				Tokens: []*entity.PoolToken{
					{Address: strings.ToLower(tc.token0), Decimals: 18, Swappable: true},
					{Address: strings.ToLower(tc.token1), Decimals: 18, Swappable: true},
				},
				Reserves: entity.PoolReserves{"0", "0"},
			}

			updated, err := tracker.GetNewPoolState(context.Background(), initPool, pool.GetNewPoolStateParams{Logs: []ethtypes.Log{{Address: common.HexToAddress(tc.poolAddr)}}})
			require.NoError(t, err)
			require.NotEmpty(t, updated.Extra)

			sim, err := NewPoolSimulator(updated, valueobject.ChainIDBSC)
			require.NoError(t, err)

			amtIn, ok := new(big.Int).SetString(tc.amountIn, 10)
			require.True(t, ok)

			res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  strings.ToLower(tc.token1),
					Amount: amtIn,
				},
				TokenOut: strings.ToLower(tc.token0),
			})
			require.NoError(t, err)
			require.NotNil(t, res.TokenAmountOut)
			require.Positive(t, res.TokenAmountOut.Amount.Sign(), "expected positive output for 10 USDT swap")
			t.Logf("%s: 10 USDT -> %s wei of token0 (gas=%d)", tc.name, res.TokenAmountOut.Amount.String(), res.Gas)
		})
	}
}
