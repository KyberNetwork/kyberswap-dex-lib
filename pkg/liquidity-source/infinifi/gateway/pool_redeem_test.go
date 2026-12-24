package gateway

import (
	"context"
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	usdcIdx, iusdIdx, siusdIdx = 0, 1, 2

	// What RedeemController.redeem could pay at block 26564706: its own 1693 wei plus what the
	// hook moves from the farms (38222156928 + 2088526765921 + 500000000000).
	redeemCap    = "2626748924542"
	redeemCapIn  = "2626748924542000000000000" // redeemCap at the 1:1 ratio, in iUSD wei
	threeMillion = "3000000000000000000000000"
	oneThousand  = "1000000000000000000000" // 1000 iUSD
	oneThousand0 = "1000000000"             // 1000 USDC
	oneMillion   = "1000000000000000000000000"
	oneMillion0  = "1000000000000"
)

// loadPoolAt26564706 returns the pool the list updater and tracker built at ethereum block 26564706.
func loadPoolAt26564706(t *testing.T) entity.Pool {
	t.Helper()
	data, err := os.ReadFile("testdata/pool_26564706.json")
	require.NoError(t, err)
	var p entity.Pool
	require.NoError(t, json.Unmarshal(data, &p))
	return p
}

func newRedeemPoolSim(t *testing.T) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(loadPoolAt26564706(t))
	require.NoError(t, err)
	return sim
}

// Expected outputs are eth_call results at block 26564706: InfiniFiGateway.redeem(to, amount, 0),
// and for siUSD siUSD.previewRedeem(amount) fed into the same redeem. Above redeemCap the chain pays
// redeemCap and queues the rest for the recipient, so the simulator gives no quote ("").
func TestPoolSimulator_RedeemMatchesChain(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: newRedeemPoolSim(t)}, map[int]map[int]map[string]string{
		iusdIdx: {usdcIdx: {
			oneThousand:                 oneThousand0, // paid in full
			oneMillion:                  oneMillion0,
			redeemCapIn:                 redeemCap,
			"2626748924543000000000000": "", // one USDC wei above the cap: paid redeemCap, was quoted 2626748924543
			threeMillion:                "", // paid redeemCap, was quoted 3000000000000
		}},
		siusdIdx: {usdcIdx: {
			oneThousand:                 "1104395392",
			"2000000000000000000000000": "2208790784967",
			threeMillion:                "", // paid redeemCap, was quoted 3313186177451
		}},
	})
}

func TestPoolSimulator_RedeemConstraints(t *testing.T) {
	t.Parallel()

	quote := func(t *testing.T, sim *PoolSimulator, amount string) (*pool.CalcAmountOutResult, error) {
		t.Helper()
		return pool.CalcAmountOut(context.Background(), testutil.LegacySim{IPoolSim: sim},
			pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10(amount)}, sim.usdc, nil)
	}

	t.Run("queued redemptions pay nothing", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		sim.Redeem.QueueLength.SetUint64(1)
		_, err := quote(t, sim, oneThousand)
		require.ErrorIs(t, err, ErrRedemptionQueued)
	})

	t.Run("paused controller", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		sim.Redeem.Paused = true
		_, err := quote(t, sim, oneThousand)
		require.ErrorIs(t, err, ErrContractPaused)
	})

	t.Run("below minimum", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		_, err := quote(t, sim, "999999999999") // worth 0 USDC wei: the hook reverts on it
		require.ErrorIs(t, err, ErrRedeemAmountTooLow)
		sim.Redeem.MinAmount.SetFromBig(bignumber.NewBig10(oneThousand))
		_, err = quote(t, sim, "999999999999999999999")
		require.ErrorIs(t, err, ErrRedeemAmountTooLow)
		out, err := quote(t, sim, oneThousand)
		require.NoError(t, err)
		assert.Equal(t, oneThousand0, out.TokenAmountOut.Amount.String())
	})

	t.Run("paused hook leaves only the controller liquidity", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		sim.Redeem.HookPaused = true
		out, err := quote(t, sim, "1693000000000000")
		require.NoError(t, err)
		assert.Equal(t, "1693", out.TokenAmountOut.Amount.String())
		_, err = quote(t, sim, "1694000000000000")
		require.ErrorIs(t, err, pool.ErrNotEnoughInventory)
	})

	t.Run("paused rebalancer reverts once a farm has liquidity", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		sim.Redeem.RebalancerPaused = true
		_, err := quote(t, sim, oneThousand)
		require.ErrorIs(t, err, ErrContractPaused)

		for i := range sim.Redeem.Farms {
			sim.Redeem.Farms[i].Liquidity.Clear()
		}
		out, err := quote(t, sim, "1693000000000000")
		require.NoError(t, err) // zero-liquidity farms are skipped before the rebalancer
		assert.Equal(t, "1693", out.TokenAmountOut.Amount.String())
	})

	t.Run("paused or unregistered farm is not pulled", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		sim.Redeem.Farms[1].Paused = true  // 38222156928
		sim.Redeem.Farms[3].IsFarm = false // 2088526765921
		out, err := quote(t, sim, "500000001693000000000000")
		require.NoError(t, err)
		assert.Equal(t, "500000001693", out.TokenAmountOut.Amount.String())
		_, err = quote(t, sim, "500000001694000000000000")
		require.ErrorIs(t, err, pool.ErrNotEnoughInventory)
	})

	t.Run("empty pools cannot pay", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		sim.Redeem.Liquidity.Clear()
		sim.Redeem.HookPaused = true
		_, err := quote(t, sim, oneThousand)
		require.ErrorIs(t, err, pool.ErrNotEnoughInventory)
	})

	t.Run("failed quotes do not change state", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		sim.Redeem.RebalancerPaused = true
		before := sim.Redeem.clone()
		_, err := quote(t, sim, threeMillion)
		require.ErrorIs(t, err, ErrContractPaused)
		assert.Equal(t, before, sim.Redeem)
	})
}

// Each row is one sequence of swaps applied to the same state.
func TestPoolSimulator_RedeemUpdateBalance(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountOutWithUpdateBalance(t, testutil.LegacySim{IPoolSim: newRedeemPoolSim(t)}, map[int]map[int][][][2]string{
		iusdIdx: {usdcIdx: {
			// paid in full twice: the farms refill the controller
			{{oneThousand, oneThousand0}, {oneThousand, oneThousand0}},
			// the first redeem drains everything: nothing is left to pay the next one
			{{redeemCapIn, redeemCap}, {"1000000000000", ""}},
			// a redeem the pool cannot pay changes nothing
			{{threeMillion, ""}, {redeemCapIn, redeemCap}},
		}},
		siusdIdx: {usdcIdx: {
			// the controller and the farms pay out, then only what is left can be redeemed
			{{"2000000000000000000000000", "2208790784967"}, {"400000000000000000000000", ""},
				{"300000000000000000000000", "331318617745"}},
		}},
	})
}

// 1M iUSD empties the first farm with liquidity, the next one pays the rest.
func TestPoolSimulator_RedeemDrainsFarmsInPriorityOrder(t *testing.T) {
	t.Parallel()
	sim := newRedeemPoolSim(t)
	var expectedSupply uint256.Int
	expectedSupply.Set(sim.IUSDSupply)
	expectedSupply.Sub(&expectedSupply, big256.FromBig(bignumber.NewBig10(oneMillion)))

	_, err := pool.CalcAmountOut(context.Background(), testutil.LegacySim{IPoolSim: sim},
		pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10(oneMillion)},
		sim.usdc, nil)
	require.NoError(t, err)
	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10(oneMillion)},
		TokenAmountOut: pool.TokenAmount{Token: sim.usdc, Amount: bignumber.NewBig10(oneMillion0)},
		Fee:            pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10("0")},
	})

	assert.Equal(t, "0", sim.Redeem.Farms[1].Liquidity.String())             // 38222156928
	assert.Equal(t, "1126748922849", sim.Redeem.Farms[3].Liquidity.String()) // 2088526765921 - the rest
	assert.Equal(t, "500000000000", sim.Redeem.Farms[4].Liquidity.String())
	assert.Equal(t, "1693", sim.Redeem.Liquidity.String())
	assert.True(t, sim.Redeem.QueueLength.IsZero())
	assert.Equal(t, expectedSupply.String(), sim.IUSDSupply.String())

	// the next redeem can only use what is left
	out, err := pool.CalcAmountOut(context.Background(), testutil.LegacySim{IPoolSim: sim},
		pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10("1626748924542000000000000")},
		sim.usdc, nil)
	require.NoError(t, err)
	assert.Equal(t, "1626748924542", out.TokenAmountOut.Amount.String())
	_, err = pool.CalcAmountOut(context.Background(), testutil.LegacySim{IPoolSim: sim},
		pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10("1626748924543000000000000")},
		sim.usdc, nil)
	require.ErrorIs(t, err, pool.ErrNotEnoughInventory)
}

func TestPoolSimulator_RedeemCloneState(t *testing.T) {
	t.Parallel()
	sim := newRedeemPoolSim(t)
	cloned, ok := sim.CloneState().(*PoolSimulator)
	require.True(t, ok)

	_, err := pool.CalcAmountOut(context.Background(), testutil.LegacySim{IPoolSim: cloned},
		pool.TokenAmount{Token: cloned.iusd, Amount: bignumber.NewBig10(redeemCapIn)},
		cloned.usdc, nil)
	require.NoError(t, err)
	testutil.LegacySim{IPoolSim: cloned}.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: cloned.iusd, Amount: bignumber.NewBig10(redeemCapIn)},
		TokenAmountOut: pool.TokenAmount{Token: cloned.usdc, Amount: bignumber.NewBig10(redeemCap)},
		Fee:            pool.TokenAmount{Token: cloned.iusd, Amount: bignumber.NewBig10("0")},
	})
	assert.Equal(t, "0", cloned.Redeem.Liquidity.String())
	assert.Equal(t, "0", cloned.Redeem.Farms[3].Liquidity.String())

	assert.Equal(t, "1693", sim.Redeem.Liquidity.String())
	assert.Equal(t, "2088526765921", sim.Redeem.Farms[3].Liquidity.String())
	assert.NotEqual(t, sim.IUSDSupply.String(), cloned.IUSDSupply.String())
}

// A redeem moves only what the hook would move: nothing while it is paused, and never from a
// paused or unregistered farm.
func TestPoolSimulator_RedeemSkipsFarmsTheHookSkips(t *testing.T) {
	t.Parallel()
	redeem := func(t *testing.T, sim *PoolSimulator, amount string) {
		t.Helper()
		in := pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10(amount)}
		out, err := pool.CalcAmountOut(context.Background(), testutil.LegacySim{IPoolSim: sim}, in, sim.usdc, nil)
		require.NoError(t, err)
		testutil.LegacySim{IPoolSim: sim}.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: in, TokenAmountOut: *out.TokenAmountOut,
			Fee: pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10("0")}})
	}
	farmLiquidity := func(sim *PoolSimulator) []string {
		var l []string
		for _, farm := range sim.Redeem.Farms {
			l = append(l, farm.Liquidity.String())
		}
		return l
	}

	t.Run("paused hook", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		sim.Redeem.HookPaused = true
		before := farmLiquidity(sim)
		redeem(t, sim, "1000000000000000")
		assert.Equal(t, before, farmLiquidity(sim))
		assert.Equal(t, "693", sim.Redeem.Liquidity.String())
	})

	t.Run("paused and unregistered farms", func(t *testing.T) {
		t.Parallel()
		sim := newRedeemPoolSim(t)
		sim.Redeem.Farms[1].Paused = true  // 38222156928
		sim.Redeem.Farms[3].IsFarm = false // 2088526765921
		redeem(t, sim, "400000000000000000000000")
		assert.Equal(t, []string{"0", "38222156928", "0", "2088526765921", "100000000000"}, farmLiquidity(sim))
		assert.Equal(t, "1693", sim.Redeem.Liquidity.String())
	})
}

// RedeemController pays mulWadDown(amount, convertRatio): at 0.8 USDC per iUSD every amount, the
// capacity boundary, the minimum and the farms drained follow the ratio, not 1:1.
func TestPoolSimulator_RedeemAtAnotherRatio(t *testing.T) {
	t.Parallel()
	newSim := func(t *testing.T) *PoolSimulator {
		sim := newRedeemPoolSim(t)
		sim.Redeem.Ratio.SetUint64(800000)
		return sim
	}
	quote := func(t *testing.T, sim *PoolSimulator, tokenIn, amount string) (*pool.CalcAmountOutResult, error) {
		t.Helper()
		return pool.CalcAmountOut(context.Background(), testutil.LegacySim{IPoolSim: sim},
			pool.TokenAmount{Token: tokenIn, Amount: bignumber.NewBig10(amount)}, sim.usdc, nil)
	}

	t.Run("quotes", func(t *testing.T) {
		t.Parallel()
		sim := newSim(t)
		for amount, expected := range map[string]string{
			oneThousand:                 "800000000",
			"3283436155677500000000000": redeemCap, // redeemCap / 0.8
			"1250000000000":             "1",       // the smallest amount worth a USDC wei
		} {
			out, err := quote(t, sim, sim.iusd, amount)
			require.NoError(t, err, amount)
			assert.Equal(t, expected, out.TokenAmountOut.Amount.String(), amount)
		}
		_, err := quote(t, sim, sim.iusd, "3283436155678750000000000") // one USDC wei above the cap
		require.ErrorIs(t, err, pool.ErrNotEnoughInventory)
		_, err = quote(t, sim, sim.iusd, "1249999999999")
		require.ErrorIs(t, err, ErrRedeemAmountTooLow)
		require.ErrorIs(t, err, pool.ErrSwapAmountBelowMin)

		unstaked, err := sim.calculateUnstake(big256.New(oneThousand))
		require.NoError(t, err)
		iusd := unstaked.ToBig()
		expected := new(big.Int).Div(new(big.Int).Mul(iusd, big.NewInt(800000)), bignumber.BONE)
		out, err := quote(t, sim, sim.siusd, oneThousand)
		require.NoError(t, err)
		assert.Equal(t, expected.String(), out.TokenAmountOut.Amount.String())
	})

	t.Run("update balance", func(t *testing.T) {
		t.Parallel()
		sim := newSim(t)
		supply := new(big.Int).Sub(sim.IUSDSupply.ToBig(), bignumber.NewBig10(oneMillion))
		in := pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10(oneMillion)}
		out, err := pool.CalcAmountOut(context.Background(), testutil.LegacySim{IPoolSim: sim}, in, sim.usdc, nil)
		require.NoError(t, err)
		assert.Equal(t, "800000000000", out.TokenAmountOut.Amount.String())
		testutil.LegacySim{IPoolSim: sim}.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: in, TokenAmountOut: *out.TokenAmountOut,
			Fee: pool.TokenAmount{Token: sim.iusd, Amount: bignumber.NewBig10("0")}})

		assert.Equal(t, "0", sim.Redeem.Farms[1].Liquidity.String())             // 38222156928
		assert.Equal(t, "1326748922849", sim.Redeem.Farms[3].Liquidity.String()) // 2088526765921 - the rest
		assert.Equal(t, "1693", sim.Redeem.Liquidity.String())
		assert.Equal(t, supply.String(), sim.IUSDSupply.String())
	})
}
