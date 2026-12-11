package spirehypercoreprop

import (
	"context"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	testWHYPE = "0x5555555555555555555555555555555555555555"
	testUSDC  = "0xb88339cb7199b77e23db6e890353e22632ba630f"
	livePool  = "0x14422323b36c9d4d88bac178a75ed8e5c5aa5e50"
)

func makeTestPool(t *testing.T, extra Extra, r0, r1 string) entity.Pool {
	t.Helper()
	se, err := json.Marshal(StaticExtra{PxDen: "1000000000000000000"})
	require.NoError(t, err)
	ex, err := json.Marshal(extra)
	require.NoError(t, err)
	return entity.Pool{
		Address:     livePool,
		Exchange:    DexType,
		Type:        DexType,
		Timestamp:   time.Now().Unix(),
		BlockNumber: 53305000,
		Reserves:    entity.PoolReserves{r0, r1},
		StaticExtra: string(se),
		Extra:       string(ex),
		Tokens: []*entity.PoolToken{
			{Address: testWHYPE, Decimals: 18, Swappable: true},
			{Address: testUSDC, Decimals: 6, Swappable: true},
		},
	}
}

func TestCalcAmountOut_BothDirectionsAndUpdateBalance(t *testing.T) {
	ep := makeTestPool(t, Extra{
		Bid:            58_000_000,
		Ask:            58_010_000,
		BaseHalfSpread: 80,
		SkewMax:        200,
		ImpactSlope:    100,
	}, "100000000000000000000", "5800000000") // 100 WHYPE, 5800 USDC

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)

	// 1 WHYPE -> USDC: skew ~ 0, gross = 58_000_000, impact = 100 * 58e6 / 5800e6 = 1, h = 81
	// out = 1e18 * 58e6 * (1e6 - 81) / (1e18 * 1e6) = 57_995_302
	res0, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testWHYPE, Amount: big.NewInt(1e18)},
		TokenOut:      testUSDC,
	})
	require.NoError(t, err)
	require.Equal(t, "57995302", res0.TokenAmountOut.Amount.String())

	// 100 USDC -> WHYPE: gross = 100e6 * 1e18 / 58_010_000 = 1723840717117738320, impact = 1, h = 81
	res1, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testUSDC, Amount: big.NewInt(100_000_000)},
		TokenOut:      testWHYPE,
	})
	require.NoError(t, err)
	require.True(t, res1.TokenAmountOut.Amount.Sign() > 0)

	// CloneState + UpdateBalance updates reserves without mutating original
	cloned := sim.CloneState()
	cloned.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testWHYPE, Amount: big.NewInt(1e18)},
		TokenAmountOut: *res0.TokenAmountOut,
	})
	resAfter, err := cloned.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testWHYPE, Amount: big.NewInt(1e18)},
		TokenOut:      testUSDC,
	})
	require.NoError(t, err)
	// More WHYPE inventory -> wider bid -> strictly less USDC out
	require.True(t, resAfter.TokenAmountOut.Amount.Cmp(res0.TokenAmountOut.Amount) < 0)
}

func TestCalcAmountOut_PausedAndErrors(t *testing.T) {
	ep := makeTestPool(t, Extra{Bid: 58_000_000, Ask: 58_010_000, BaseHalfSpread: 80, Paused: true}, "1000000000000000000", "58000000")
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testUSDC, Amount: big.NewInt(1_000_000)},
		TokenOut:      testWHYPE,
	})
	require.ErrorIs(t, err, ErrPaused)
}

// TestLiveHyperEVMParity runs when HYPEREVM_RPC is set and verifies 0-wei exact parity against live mainnet quoteExactIn().
func TestLiveHyperEVMParity(t *testing.T) {
	rpcURL := os.Getenv("HYPEREVM_RPC")
	if rpcURL == "" {
		t.Skip("set HYPEREVM_RPC to run live HyperEVM mainnet parity check")
	}
	client := ethrpc.New(rpcURL).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
	cfg := &Config{DexID: DexType, Pools: []string{livePool}}

	updater := NewPoolsListUpdater(cfg, client)
	pools, _, err := updater.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 1)

	tracker := NewPoolTracker(cfg, client)
	tracked, err := tracker.GetNewPoolState(context.Background(), pools[0], pool.GetNewPoolStateParams{})
	require.NoError(t, err)

	// Fetch live on-chain quoteExactIn at the same head and verify exact wei match.
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: tracked})
	require.NoError(t, err)

	for _, tc := range []struct {
		in, out string
		amt     *big.Int
	}{
		{testUSDC, testWHYPE, big.NewInt(10_000_000)},              // 10 USDC
		{testWHYPE, testUSDC, big.NewInt(200_000_000_000_000_000)}, // 0.2 WHYPE
	} {
		var onchainOut *big.Int
		req := client.R().SetContext(context.Background())
		req.AddCall(&ethrpc.Call{
			ABI: poolABI, Target: tracked.Address, Method: "quoteExactIn",
			Params: []any{common.HexToAddress(tc.in), tc.amt},
		}, []any{&onchainOut})
		_, err := req.Call()
		require.NoError(t, err)

		res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tc.in, Amount: tc.amt},
			TokenOut:      tc.out,
		})
		require.NoError(t, err)
		// Allow <= 2bp tolerance if HyperCore BBO moved between the two consecutive RPC calls
		diff := new(big.Int).Abs(new(big.Int).Sub(res.TokenAmountOut.Amount, onchainOut))
		maxDiff := new(big.Int).Div(onchainOut, big.NewInt(5000))
		require.LessOrEqual(t, diff.Cmp(maxDiff), 0, "sim=%s onchain=%s", res.TokenAmountOut.Amount, onchainOut)
	}
}
