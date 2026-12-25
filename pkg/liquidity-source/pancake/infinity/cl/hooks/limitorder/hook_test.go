package limitorder

import (
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/cl"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// The hook's gas follows the distance the swap moves the tick, so no constant fits both a 5-step and a 2528-step swap.
// Gas is the sum of the beforeSwap and afterSwap frames of Tenderly simulations on BSC, none of which filled an order.
func TestAfterSwapGasMatchesChain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tick, nextTick, spacing int
		gas                     int64
	}{
		{72940, 72892, 10, 34676},
		{72940, 72996, 10, 34645},
		{58330, 58047, 10, 120212},
		{61370, 63022, 10, 614447},
		{3029, 1623, 1, 5875618},
		{61398, 59409, 1, 8814520},
		{-11566, -9469, 1, 9391753},
		{61343, 63871, 1, 11797349},
	} {
		res, err := (&Hook{}).AfterSwap(&cl.AfterSwapParams{Tick: tc.tick, NextTick: tc.nextTick, TickSpacing: tc.spacing})
		require.NoError(t, err)
		require.InEpsilon(t, tc.gas, res.Gas, 0.03)
	}
}

func TestTickIndexRoundsDown(t *testing.T) {
	t.Parallel()
	for tick, want := range map[int]int{-11: -2, -10: -1, -1: -1, 0: 0, 9: 0, 10: 1} {
		require.Equal(t, want, tickIndex(tick, 10), tick)
	}
}

// Both quote directions must hand the hook the swap's own ticks: the hook's gas is all that differs from a hookless pool.
func TestSimulatorPassesTicks(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../sample_pool.json")
	require.NoError(t, err)
	newSim := func(hook string) *cl.PoolSimulator {
		var p entity.Pool
		require.NoError(t, json.Unmarshal(data, &p))
		var static map[string]any
		require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &static))
		static["hooks"], static["tS"] = hook, 10
		b, err := json.Marshal(static)
		require.NoError(t, err)
		p.StaticExtra = string(b)
		sim, err := cl.NewPoolSimulator(p, valueobject.ChainIDBSC)
		require.NoError(t, err)
		return sim
	}
	plain := newSim("0x" + strings.Repeat("0", 40))
	withHook := newSim("0x6AdC560aF85377f9a73d17c658D798c9B39186e8")
	wbnb, usdt := plain.GetTokens()[0], plain.GetTokens()[1]
	amount, _ := new(big.Int).SetString("500000000000000000000", 10)

	hookGas := func(info any) int64 {
		next := info.(cl.SwapInfo).NextStateTickCurrent
		require.Greater(t, plain.V3Pool.TickCurrent-next, 20)
		res, err := (&Hook{}).AfterSwap(&cl.AfterSwapParams{Tick: plain.V3Pool.TickCurrent, NextTick: next, TickSpacing: 10})
		require.NoError(t, err)
		return res.Gas
	}

	out := testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: wbnb, Amount: amount}, TokenOut: usdt}
	want, err := testutil.QuoteOut(plain, out)
	require.NoError(t, err)
	got, err := testutil.QuoteOut(withHook.CloneState(), out)
	require.NoError(t, err)
	require.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
	require.Equal(t, want.Gas+hookGas(got.SwapInfo), got.Gas)

	in := testutil.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: usdt, Amount: want.TokenAmountOut.Amount}, TokenIn: wbnb}
	wantIn, err := testutil.CalcAmountInNative(plain, in)
	require.NoError(t, err)
	gotIn, err := testutil.CalcAmountInNative(withHook, in)
	require.NoError(t, err)
	require.Equal(t, wantIn.Gas+hookGas(gotIn.SwapInfo), gotIn.Gas)
}
