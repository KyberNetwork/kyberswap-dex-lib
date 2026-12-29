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
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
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
	extra.SpotPx, extra.MaxDev = (extra.Bid+extra.Ask)/2, 5000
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
	res0, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testWHYPE, Amount: big.NewInt(1e18)},
		TokenOut:      testUSDC,
	})
	require.NoError(t, err)
	require.Equal(t, "57995302", res0.TokenAmountOut.Amount.String())

	// 100 USDC -> WHYPE: gross = 100e6 * 1e18 / 58_010_000 = 1723840717117738320, impact = 1, h = 81
	res1, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testUSDC, Amount: big.NewInt(100_000_000)},
		TokenOut:      testWHYPE,
	})
	require.NoError(t, err)
	require.Equal(t, "1723701097328854683", res1.TokenAmountOut.Amount.String())

	// CloneState + UpdateBalance updates reserves without mutating original
	cloned := sim.CloneState()
	testutil.LegacySim{IPoolSim: cloned}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testWHYPE, Amount: big.NewInt(1e18)},
		TokenAmountOut: *res0.TokenAmountOut,
	})
	require.Equal(t, "101000000000000000000", cloned.GetReserves()[0].String())
	require.Equal(t, "100000000000000000000", sim.GetReserves()[0].String())
	resAfter, err := testutil.QuoteOut(cloned, testutil.CalcAmountOutParams{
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
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testUSDC, Amount: big.NewInt(1_000_000)},
		TokenOut:      testWHYPE,
	})
	require.ErrorIs(t, err, ErrPaused)
}

// At spotPx 57_715_000 and maxDev 5000 pips the chain tolerates |mid2 - 2px| <= 577_150.
func TestCalcAmountOut_SpotDeviation(t *testing.T) {
	ep := makeTestPool(t, Extra{Bid: 58_000_000, Ask: 58_010_000}, "100000000000000000000", "5800000000")
	for _, tc := range []struct {
		spotPx uint64
		skip   bool
		err    error
	}{{spotPx: 58_005_000}, {spotPx: 57_715_000, err: ErrSpotDeviation}, {spotPx: 57_715_000, skip: true},
		{spotPx: 0, err: ErrSpotDeviation}} {
		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(ep.Extra), &extra))
		extra.SpotPx, extra.SkipSpotCheck = tc.spotPx, tc.skip
		raw, err := json.Marshal(extra)
		require.NoError(t, err)
		p := ep
		p.Extra = string(raw)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: testWHYPE, Amount: big.NewInt(1e18)},
			TokenOut:      testUSDC,
		})
		require.ErrorIs(t, err, tc.err)
	}
}

func TestCalcAmountIn(t *testing.T) {
	ep := makeTestPool(t, Extra{Bid: 58_000_000, Ask: 58_010_000, BaseHalfSpread: 80, SkewMax: 200,
		ImpactSlope: 50_000}, "100000000000000000000", "5800000000")
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: sim})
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

	// One multicall for the tracked state and the chain's own quotes: HyperCore precompiles only serve the head.
	amounts := []*big.Int{big.NewInt(10_000_000), big.NewInt(20_000_000_000_000_000)} // 10 USDC, 0.02 WHYPE
	tokens := []string{testUSDC, testWHYPE}
	onchain := make([]*big.Int, len(amounts))
	var (
		bbo      bboRes
		reserves reservesRes
		params   paramsRes
		spotPx   uint64
	)
	req := client.R().SetContext(context.Background())
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: livePool, Method: "coreBbo"}, []any{&bbo})
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: livePool, Method: "getReserves"}, []any{&reserves})
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: livePool, Method: "params"}, []any{&params})
	req.AddCall(&ethrpc.Call{ABI: spotPxABI, Target: spotPxPrecompile, Params: []any{uint32(107)}}, []any{&spotPx})
	for i := range amounts {
		req.AddCall(&ethrpc.Call{ABI: poolABI, Target: livePool, Method: "quoteExactIn",
			Params: []any{common.HexToAddress(tokens[i]), amounts[i]}}, []any{&onchain[i]})
	}
	_, err = req.Aggregate()
	require.NoError(t, err)

	tracked, err := NewPoolTracker(cfg, client).GetNewPoolState(context.Background(), pools[0],
		pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	extra, err := json.Marshal(Extra{Bid: bbo.Bid.Uint64(), Ask: bbo.Ask.Uint64(),
		BaseHalfSpread: params.BaseHalfSpread, SkewMax: params.SkewMax, ImpactSlope: params.ImpactSlope,
		Paused: params.Paused, SpotPx: spotPx, MaxDev: params.MaxDev, SkipSpotCheck: params.SkipSpotCheck})
	require.NoError(t, err)
	tracked.Extra = string(extra)
	tracked.Reserves = entity.PoolReserves{reserves.Reserve0.Dec(), reserves.Reserve1.Dec()}

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: tracked})
	require.NoError(t, err)
	for i, amount := range amounts {
		res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tokens[i], Amount: amount},
			TokenOut:      tokens[1-i],
		})
		require.NoError(t, err)
		require.Equal(t, onchain[i].String(), res.TokenAmountOut.Amount.String())
	}
}
