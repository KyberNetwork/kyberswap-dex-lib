package composablestable

import (
	"math/big"
	"slices"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	cloneBpt  = "0x01536b22ea06e4a315e3daaf05a12683ed4dc14c"
	cloneTok1 = "0x571f54d23cdf2211c83e9a0cbd92aca36c48fa02"
	cloneUsdc = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	cloneTok3 = "0xaf4ce7cd4f8891ecf1799878c3e9a35b8be57e09"
)

// newCloneTestPool is TestBptSwap's ver 5 pool (a rate provider on token 3) built through the factory path, so the
// regular and BPT simulators share the pool's reserve slice as they do in production.
func newCloneTestPool(t *testing.T) *PoolSimulator {
	t.Helper()
	extra := Extra{
		ScalingFactors: []*uint256.Int{uint256.MustFromDecimal("1000000000000000000"),
			uint256.MustFromDecimal("1000000000000000000"), uint256.MustFromDecimal("1000000000000000000000000000000"),
			uint256.MustFromDecimal("1008208139884891050")},
		BptTotalSupply: uint256.MustFromDecimal("2596148429318671447367809085209495"),
		Amp:            uint256.NewInt(200000),
		LastJoinExit: LastJoinExitData{LastJoinExitAmplification: uint256.NewInt(200000),
			LastPostJoinExitInvariant: uint256.MustFromDecimal("51369044740270984486699")},
		RateProviders: []string{"0x0000000000000000000000000000000000000000",
			"0x0000000000000000000000000000000000000000", "0x0000000000000000000000000000000000000000",
			"0xd8689e8740c23d73136744817347fd6ac464e842"},
		TokenRateCaches: []TokenRateCache{{}, {}, {}, {Rate: uint256.MustFromDecimal("1008208139884891050"),
			OldRate: uint256.MustFromDecimal("1008130755672919714"), Duration: uint256.NewInt(10800),
			Expires: uint256.NewInt(1700764235)}},
		SwapFeePercentage: uint256.NewInt(500000000000000),
		ProtocolFeePercentageCache: map[int]*uint256.Int{feeTypeSwap: uint256.NewInt(500000000000000000),
			feeTypeYield: uint256.NewInt(500000000000000000)},
		IsTokenExemptFromYieldProtocolFee: []bool{false, false, false, false},
	}
	ex, err := json.Marshal(extra)
	require.NoError(t, err)
	st, err := json.Marshal(StaticExtra{PoolID: cloneBpt + "000000000000000000000001", PoolTypeVer: poolTypeVer5,
		BptIndex: 0, Vault: "0xba12222222228d8ba445958a75a0704d566bf2c8"})
	require.NoError(t, err)
	ep := entity.Pool{Address: cloneBpt, Exchange: DexType, Type: DexType, Extra: string(ex), StaticExtra: string(st),
		Reserves: []string{"2596148429267353763156769271943231", "20405000000000000000000", "10406089385",
			"20404838434804858833196"}}
	for _, tok := range []string{cloneBpt, cloneTok1, cloneUsdc, cloneTok3} {
		ep.Tokens = append(ep.Tokens, &entity.PoolToken{Address: tok, Swappable: true})
	}
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

func cloneE(n int64, dec int) *big.Int {
	return new(big.Int).Mul(big.NewInt(n), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(dec)), nil))
}

func TestCloneStateIsolatedCopy(t *testing.T) {
	sim := newCloneTestPool(t)
	testutil.TestCloneIsolation(t, sim, []testutil.CloneSwap{
		{TokenIn: cloneTok1, TokenOut: cloneTok3, AmountIn: cloneE(100, 18)},  // regular
		{TokenIn: cloneUsdc, TokenOut: cloneBpt, AmountIn: cloneE(1_000, 6)},  // join (BPT out)
		{TokenIn: cloneTok3, TokenOut: cloneUsdc, AmountIn: cloneE(50, 18)},   // regular
		{TokenIn: cloneBpt, TokenOut: cloneTok3, AmountIn: cloneE(200, 18)},   // exit (BPT in)
		{TokenIn: cloneUsdc, TokenOut: cloneTok1, AmountIn: cloneE(2_000, 6)}, // regular
		{TokenIn: cloneTok1, TokenOut: cloneBpt, AmountIn: cloneE(30, 18)},    // join
	})
}

// The three pool.Pool copies (the pool's and its two simulators') share one reserve slice; a clone keeps that.
func TestCloneStateKeepsSharedReserves(t *testing.T) {
	cl := newCloneTestPool(t).CloneState().(*PoolSimulator)
	require.Same(t, &cl.Info.Reserves[0], &cl.regularSimulator.Info.Reserves[0])
	require.Same(t, &cl.Info.Reserves[0], &cl.bptSimulator.Info.Reserves[0])
}

// A simulator whose reserve slice is not the pool's (NewPoolSimulator never builds one) still gets a copy of its own.
func TestCloneStateCopiesUnsharedReserves(t *testing.T) {
	sim := newCloneTestPool(t)
	sim.regularSimulator.Info.Reserves = slices.Clone(sim.Info.Reserves)
	sim.bptSimulator.Info.Reserves = slices.Clone(sim.Info.Reserves)
	cl := sim.CloneState().(*PoolSimulator)
	require.NotSame(t, &sim.regularSimulator.Info.Reserves[0], &cl.regularSimulator.Info.Reserves[0])
	require.NotSame(t, &sim.bptSimulator.Info.Reserves[0], &cl.bptSimulator.Info.Reserves[0])
	testutil.TestCloneIsolation(t, sim, []testutil.CloneSwap{
		{TokenIn: cloneTok1, TokenOut: cloneTok3, AmountIn: cloneE(100, 18)}, // regular
		{TokenIn: cloneUsdc, TokenOut: cloneBpt, AmountIn: cloneE(1_000, 6)}, // join (BPT out)
		{TokenIn: cloneBpt, TokenOut: cloneTok3, AmountIn: cloneE(200, 18)},  // exit (BPT in)
	})
}
