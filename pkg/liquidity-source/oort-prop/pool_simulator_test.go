package oortprop

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func simulatorPool(t *testing.T, s Snapshot) entity.Pool {
	t.Helper()
	p := entity.Pool{
		Address: pairAddress, Type: DexType, Exchange: DexType, BlockNumber: 102,
		Tokens:   []*entity.PoolToken{{Address: "a"}, {Address: "b"}},
		Reserves: entity.PoolReserves{s.Reserve0.Dec(), s.Reserve1.Dec()},
	}
	e := Extra{Snapshot: s, ExpiresAtMs: time.Now().Add(time.Second).UnixMilli(), ExecutorExempt: true}
	require.NoError(t, e.store(&p))
	return p
}

func simulator(t *testing.T, s Snapshot) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: simulatorPool(t, s)})
	require.NoError(t, err)
	return sim
}

func spend(amount uint256.Int) pool.CalcAmtOutParams {
	return pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: "a", Amount: amount}, TokenOut: "b"}
}

func receive(amount uint256.Int) pool.CalcAmtInParams {
	return pool.CalcAmtInParams{TokenIn: "a", TokenAmountOut: pool.TokenAmt{Token: "b", Amount: amount}}
}

func TestNativeSimulator(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	calls := f.calls
	p.Tokens = []*entity.PoolToken{{Address: "a"}, {Address: "b"}}
	require.True(t, valueobject.IsPropAMMSource(DexType))
	require.Contains(t, pool.CanCalcAmountIn, DexType)
	factory := pool.FactoryPoolSim(DexType)
	require.NotNil(t, factory)
	sim, err := factory(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	require.IsType(t, &PoolSimulator{}, sim)
	require.Equal(t, PoolMeta{BlockNumber: 102, ZeroForOne: true}, sim.GetMetaInfo("a", "b"))
	require.Equal(t, PoolMeta{BlockNumber: 102}, sim.GetMetaInfo("b", "a"))
	testutil.TestCalcAmtOutIPoolSim(t, sim, map[int]map[int]map[string]string{
		0: {1: {"100000000": "100825380", "0": ""}, 0: {"100000000": ""}},
		1: {0: {"100000000": "98301574"}},
	})
	testutil.TestCalcAmountInIPoolSim(t, sim, map[int]map[int]map[string]string{
		0: {1: {"100000000": "99181377", "0": ""}},
		1: {0: {"100000000": "101727773"}},
	})
	testutil.TestCloneStateIPoolSim(t, sim, spend(uint256.Int{100_000_000}))
	require.Equal(t, calls, f.calls)
}

func TestSimulatorInverse(t *testing.T) {
	sim := simulator(t, fundedSnapshot(t))
	initial := sim.CloneState()
	for _, tokens := range [][2]string{{"a", "b"}, {"b", "a"}} {
		for _, amount := range []uint64{1, 5_000_000_000, 10_000_000_000} {
			target := pool.TokenAmt{Token: tokens[1], Amount: uint256.Int{amount}}
			in, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenIn: tokens[0], TokenAmountOut: target})
			require.NoError(t, err)
			require.Nil(t, in.RemainingTokenAmountOut)
			params := pool.CalcAmtOutParams{TokenAmountIn: *in.TokenAmountIn, TokenOut: tokens[1]}
			out, err := sim.CalcAmtOut(params)
			require.NoError(t, err)
			require.Nil(t, out.RemainingTokenAmountIn)
			require.False(t, out.TokenAmountOut.Amount.Lt(&target.Amount))
			require.Equal(t, out.SwapInfo, in.SwapInfo)
			require.Positive(t, in.Gas)
			require.Equal(t, in.Gas, out.Gas)
			params.TokenAmountIn.Amount.SubUint64(&params.TokenAmountIn.Amount, 1)
			below, err := sim.CalcAmtOut(params)
			require.True(t, err != nil || below.TokenAmountOut.Amount.Lt(&target.Amount))
		}
	}
	require.Equal(t, initial, sim)
}

func TestSimulatorRebate(t *testing.T) {
	s := fundedSnapshot(t)
	s.Fees.HighestFloor = *int256.MustFromDec("-500696784690098551367057118")
	sim := simulator(t, s)
	params := spend(uint256.Int{5_000_000_000})
	first, err := sim.CalcAmtOut(params)
	require.NoError(t, err)
	clone := sim.CloneState()
	clone.UpdateState(pool.UpdateStateParams{SwapInfo: first.SwapInfo})
	require.Equal(t, []uint256.Int{{25_000_000_000}, {1_994_999_902_605}}, clone.GetReserves())
	_, err = clone.CalcAmtOut(params)
	require.ErrorIs(t, err, errInsufficientRebate)
	_, err = clone.(pool.ICalcAmtIn).CalcAmtIn(receive(uint256.Int{5_000_000_000}))
	require.ErrorIs(t, err, errInsufficientRebate)
	clone.GetTokens()[0] = "changed"
	clone.GetReserves()[0].Clear()
	again, err := sim.CalcAmtOut(params)
	require.NoError(t, err)
	require.Equal(t, first, again)
	require.Equal(t, []uint256.Int{s.Reserve0, s.Reserve1}, sim.GetReserves())
}

func TestSimulatorPartialFills(t *testing.T) {
	s := protocolSnapshot()
	s.Reserve0.Clear()
	s.Reserve1 = *uint256.MustFromDecimal("5192296858534827628530496329220095")
	s.Oracle = OracleQuote{PriceE6: 1}
	s.Decimals0, s.Decimals1 = 0, 18
	s.Parameters = CurveParameters{1153036796757307661, 924327556691537628, 576393285013534, 924327556691537628}
	sim := simulator(t, s)
	seed := *uint256.MustFromDecimal("5194374304289312641666")
	// The exact-output seed overshoots the last atom when executed as exact input.
	c, err := prepareCurve(s)
	require.NoError(t, err)
	_, err = c.quoteExactIn(true, seed)
	require.Error(t, err)
	best := sub(seed, *big256.U1)
	fill, err := c.quoteExactIn(true, best)
	require.NoError(t, err)
	in, err := sim.CalcAmtIn(receive(s.Reserve1))
	require.NoError(t, err)
	require.Equal(t, best, in.TokenAmountIn.Amount)
	require.Equal(t, &pool.TokenAmt{Token: "b", Amount: uint256.Int{432_392_866_242}}, in.RemainingTokenAmountOut)
	out, err := sim.CalcAmtOut(spend(seed))
	require.NoError(t, err)
	require.Equal(t, &pool.TokenAmt{Token: "a", Amount: *big256.U1}, out.RemainingTokenAmountIn)
	require.Equal(t, fill.AmountOut, out.TokenAmountOut.Amount)
	require.Equal(t, in.SwapInfo, out.SwapInfo)

	// A request one atom below the achieved output still pays the same input.
	surplus, err := sim.CalcAmtIn(receive(sub(fill.AmountOut, *big256.U1)))
	require.NoError(t, err)
	require.Nil(t, surplus.RemainingTokenAmountOut)
	require.Equal(t, in.SwapInfo, surplus.SwapInfo)
	sim.UpdateState(pool.UpdateStateParams{SwapInfo: surplus.SwapInfo})
	require.Equal(t, []uint256.Int{best, in.RemainingTokenAmountOut.Amount}, sim.GetReserves())
}

func TestSimulatorCapacity(t *testing.T) {
	s := protocolSnapshot()
	s.Reserve0 = sub(*big256.UMaxU112, uint256.Int{1_000_000})
	sim := simulator(t, s)
	out, err := sim.CalcAmtOut(spend(*big256.UMax))
	require.NoError(t, err)
	require.Equal(t, sub(*big256.UMax, uint256.Int{1_000_000}), out.RemainingTokenAmountIn.Amount)
	in, err := sim.CalcAmtIn(receive(*big256.UMax))
	require.NoError(t, err)
	require.Equal(t, sub(*big256.UMax, out.TokenAmountOut.Amount), in.RemainingTokenAmountOut.Amount)
	retry, err := sim.CalcAmtIn(receive(out.TokenAmountOut.Amount))
	require.NoError(t, err)
	require.Equal(t, retry.TokenAmountIn, in.TokenAmountIn)
	sim.UpdateState(pool.UpdateStateParams{SwapInfo: out.SwapInfo})
	_, err = sim.CalcAmtOut(spend(*big256.U1))
	require.Error(t, err)
}

func TestSimulatorExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := simulatorPool(t, protocolSnapshot())
		params := pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}}
		sim, err := NewPoolSimulator(params)
		require.NoError(t, err)
		time.Sleep(time.Second)
		_, err = sim.CalcAmtOut(spend(uint256.Int{100}))
		require.Error(t, err)
		_, err = sim.CalcAmtIn(receive(uint256.Int{100}))
		require.Error(t, err)
		_, err = NewPoolSimulator(params)
		require.Error(t, err)
		params.Opts.StaleCheck = false
		sim, err = NewPoolSimulator(params)
		require.NoError(t, err)
		_, err = sim.CalcAmtIn(receive(uint256.Int{100}))
		require.NoError(t, err)
	})
}

func TestSimulatorInvalidPool(t *testing.T) {
	for _, change := range []func(*entity.Pool){
		func(p *entity.Pool) { p.Extra = "{}" },
		func(p *entity.Pool) { p.Tokens[0] = nil },
		func(p *entity.Pool) { p.Tokens[1] = p.Tokens[0] },
		func(p *entity.Pool) { p.Reserves[1] = "0" },
	} {
		p := simulatorPool(t, protocolSnapshot())
		change(&p)
		_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.Error(t, err)
	}
}

func TestSimulatorUnavailable(t *testing.T) {
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.Pauses.ZeroForOne = true },
		func(s *Snapshot) { s.Oracle.PriceE6 = 0 },
		func(s *Snapshot) { s.Reserve1.Clear() },
	} {
		s := protocolSnapshot()
		change(&s)
		sim := simulator(t, s)
		_, err := sim.CalcAmtOut(spend(uint256.Int{100}))
		require.Error(t, err)
		_, err = sim.CalcAmtIn(receive(uint256.Int{100}))
		require.Error(t, err)
	}
}
