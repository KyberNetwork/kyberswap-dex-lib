package prop

import (
	"math/big"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	testWETH = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"
	testUSDC = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
)

func mustSim(t *testing.T, ladders [2][]ladder.Point, bal0, bal1 *big.Int) *PoolSimulator {
	t.Helper()

	extraBytes, err := json.Marshal(Extra{Ladders: ladders})
	require.NoError(t, err)

	staticBytes, err := json.Marshal(StaticExtra{RouterAddress: "0x5cdbe59400cc2efdcc2b54acca4a99fe00dd588c"})
	require.NoError(t, err)

	p := entity.Pool{
		Address:  "kipseli-prop_" + testWETH + "_" + testUSDC,
		Exchange: DexType,
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: testWETH, Decimals: 18, Swappable: true},
			{Address: testUSDC, Decimals: 6, Swappable: true},
		},
		Reserves:    entity.PoolReserves{bal0.String(), bal1.String()},
		Extra:       string(extraBytes),
		StaticExtra: string(staticBytes),
		Timestamp:   time.Now().Unix(),
	}

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	return sim
}

func calcOut(t *testing.T, sim *PoolSimulator, tokenIn, tokenOut string, amountIn *big.Int) (*big.Int, error) {
	t.Helper()
	limit := swaplimit.NewInventory(DexType, sim.CalcLimit())
	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: tokenIn, Amount: *uint256.MustFromBig(amountIn)},
		TokenOut:      tokenOut,
		Limit:         limit,
	})
	if err != nil {
		return nil, err
	}
	return res.TokenAmountOut.Amount.ToBig(), nil
}

func TestPoolSimulator_GasByChain(t *testing.T) {
	ladders := [2][]ladder.Point{
		{{1e18, 3000e6}},
		{{3000e6, 1e18}},
	}
	extraBytes, err := json.Marshal(Extra{Ladders: ladders})
	require.NoError(t, err)
	staticBytes, err := json.Marshal(StaticExtra{RouterAddress: "0x5cdbe59400cc2efdcc2b54acca4a99fe00dd588c"})
	require.NoError(t, err)

	p := entity.Pool{
		Address:  "kipseli-prop_" + testWETH + "_" + testUSDC,
		Exchange: DexType,
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: testWETH, Decimals: 18, Swappable: true},
			{Address: testUSDC, Decimals: 6, Swappable: true},
		},
		Reserves:    entity.PoolReserves{"9000000000000000000", "30000000000"},
		Extra:       string(extraBytes),
		StaticExtra: string(staticBytes),
		Timestamp:   time.Now().Unix(),
	}

	cases := []struct {
		name    string
		chainID valueobject.ChainID
		wantGas int64
	}{
		{name: "ethereum", chainID: valueobject.ChainIDEthereum, wantGas: defaultGasByChain[valueobject.ChainIDEthereum]},
		{name: "base", chainID: valueobject.ChainIDBase, wantGas: defaultGas},
		{name: "other chain fallback", chainID: valueobject.ChainIDArbitrumOne, wantGas: defaultGas},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sim, err := NewPoolSimulator(pool.FactoryParams{
				EntityPool: p,
				ChainID:    tc.chainID,
			})
			require.NoError(t, err)
			require.Equal(t, tc.wantGas, sim.Gas)

			limit := swaplimit.NewInventory(DexType, sim.CalcLimit())
			res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
				TokenAmountIn: pool.TokenAmt{Token: testWETH, Amount: *uint256.NewInt(1e18)},
				TokenOut:      testUSDC,
				Limit:         limit,
			})
			require.NoError(t, err)
			require.Equal(t, tc.wantGas, res.Gas)
		})
	}
}

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	ladders := [2][]ladder.Point{
		{{1e18, 3000e6}, {2e18, 5990e6}},
		{{3000e6, 1e18}, {5990e6, 2e18}},
	}
	sim := mustSim(t, ladders, big.NewInt(9e18), big.NewInt(30000e6))

	out, err := calcOut(t, sim, testWETH, testUSDC, big.NewInt(1e18))
	require.NoError(t, err)
	require.Equal(t, big.NewInt(3000e6).String(), out.String())

	// beyond the ladder's last probed point -> ErrAmountInTooLarge from the spline
	_, err = calcOut(t, sim, testWETH, testUSDC, big.NewInt(3e18))
	require.Error(t, err)
}

func TestPoolSimulator_UpdateBalanceConsumesLadder(t *testing.T) {
	ladders := [2][]ladder.Point{
		{{1e18, 3000e6}, {2e18, 5990e6}},
		{{3000e6, 1e18}, {5990e6, 2e18}},
	}
	sim := mustSim(t, ladders, big.NewInt(9e18), big.NewInt(30000e6))

	limit := swaplimit.NewInventory(DexType, sim.CalcLimit())
	res, err := testutil.CalcAmountOutNative(sim, pool.TokenAmount{Token: testWETH, Amount: big.NewInt(1e18)}, testUSDC, limit)
	require.NoError(t, err)

	sim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: testWETH, Amount: *uint256.MustFromBig(big.NewInt(1e18))},
		TokenAmountOut: pool.TokenAmt{Token: res.TokenAmountOut.Token, Amount: *uint256.MustFromBig(res.TokenAmountOut.Amount)},
		SwapLimit:      limit,
	})

	// a second 1e18 swap now needs the ladder's second knot (2e18 total consumed)
	out2, err := calcOut(t, sim, testWETH, testUSDC, big.NewInt(1e18))
	require.NoError(t, err)
	require.Equal(t, new(big.Int).Sub(big.NewInt(5990e6), res.TokenAmountOut.Amount).String(), out2.String())
}

func TestPoolSimulator_CloneStateIsolatesReserves(t *testing.T) {
	ladders := [2][]ladder.Point{
		{{1e18, 3000e6}},
		{{3000e6, 1e18}},
	}
	sim := mustSim(t, ladders, big.NewInt(9e18), big.NewInt(30000e6))

	cloned := sim.CloneState().(*PoolSimulator)
	limit := swaplimit.NewInventory(DexType, sim.CalcLimit())
	res, err := testutil.CalcAmountOutNative(sim, pool.TokenAmount{Token: testWETH, Amount: big.NewInt(1e18)}, testUSDC, limit)
	require.NoError(t, err)
	sim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: testWETH, Amount: *uint256.MustFromBig(big.NewInt(1e18))},
		TokenAmountOut: pool.TokenAmt{Token: res.TokenAmountOut.Token, Amount: *uint256.MustFromBig(res.TokenAmountOut.Amount)},
		SwapLimit:      limit,
	})

	require.NotEqual(t, sim.GetReserves()[0].String(), cloned.GetReserves()[0].String())
}

// Stale stored Extra written before "so" was dropped must still load, and Extra must not
// write the key again.
func TestExtra_NoStateOverrides(t *testing.T) {
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(`{"l":[[],[]],"so":{"0x01":{"0x02":"0x03"}}}`), &e))
	out, err := json.Marshal(e)
	require.NoError(t, err)
	require.NotContains(t, string(out), `"so"`)
}

// The encoder quotes through quoteKipseliTitan, which calls preSwapQuote on the router's swapImpl
// (the router has none), so the pool's Extra must carry it into the swap meta.
func TestPoolSimulator_MetaCarriesSwapImpl(t *testing.T) {
	const swapImpl = "0x054f0377e07d2f460151f935dffc4d880017e63a"
	sim := mustSim(t, [2][]ladder.Point{}, big.NewInt(1), big.NewInt(1))
	require.Empty(t, sim.GetMetaInfo(testWETH, testUSDC).(PoolMetaInfo).SwapImpl, "pools stored before swapImpl was tracked")

	extra, err := json.Marshal(Extra{SwapImpl: swapImpl})
	require.NoError(t, err)
	ep := entity.Pool{
		Address: "p", Exchange: DexType, Type: DexType, Extra: string(extra),
		StaticExtra: `{"routerAddress":"0x5cdbe59400cc2efdcc2b54acca4a99fe00dd588c"}`,
		Tokens:      []*entity.PoolToken{{Address: testWETH, Decimals: 18}, {Address: testUSDC, Decimals: 6}},
		Reserves:    entity.PoolReserves{"1", "1"}, Timestamp: time.Now().Unix(),
	}
	sim, err = NewPoolSimulator(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	meta := sim.GetMetaInfo(testWETH, testUSDC).(PoolMetaInfo)
	require.Equal(t, swapImpl, meta.SwapImpl)
	require.Equal(t, "0x5cdbe59400cc2efdcc2b54acca4a99fe00dd588c", meta.RouterAddress)
}
