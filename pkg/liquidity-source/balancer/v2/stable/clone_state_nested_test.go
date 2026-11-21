package stable

import (
	"math/big"
	"slices"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	composablestable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/composable-stable"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	csBpt  = "0x01536b22ea06e4a315e3daaf05a12683ed4dc14c"
	csTok1 = "0x571f54d23cdf2211c83e9a0cbd92aca36c48fa02"
	csUsdc = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	csTok3 = "0xaf4ce7cd4f8891ecf1799878c3e9a35b8be57e09"
)

// newCSBase is composable-stable's TestBptSwap ver 5 pool built through its factory: as a base pool its UpdateBalance
// writes its reserves (and token rate caches) whatever the SwapInfo, so a meta pool's swaps through it reach it.
func newCSBase(t *testing.T) *composablestable.PoolSimulator {
	t.Helper()
	u := uint256.MustFromDecimal
	extra := composablestable.Extra{
		ScalingFactors: []*uint256.Int{u("1000000000000000000"), u("1000000000000000000"),
			u("1000000000000000000000000000000"), u("1008208139884891050")},
		BptTotalSupply: u("2596148429318671447367809085209495"),
		Amp:            uint256.NewInt(200000),
		LastJoinExit: composablestable.LastJoinExitData{LastJoinExitAmplification: uint256.NewInt(200000),
			LastPostJoinExitInvariant: u("51369044740270984486699")},
		RateProviders: []string{"0x0000000000000000000000000000000000000000",
			"0x0000000000000000000000000000000000000000", "0x0000000000000000000000000000000000000000",
			"0xd8689e8740c23d73136744817347fd6ac464e842"},
		TokenRateCaches: []composablestable.TokenRateCache{{}, {}, {}, {Rate: u("1008208139884891050"),
			OldRate: u("1008130755672919714"), Duration: uint256.NewInt(10800), Expires: uint256.NewInt(1700764235)}},
		SwapFeePercentage: uint256.NewInt(500000000000000),
		ProtocolFeePercentageCache: map[int]*uint256.Int{0: uint256.NewInt(500000000000000000), // swap
			2: uint256.NewInt(500000000000000000)}, // yield
		IsTokenExemptFromYieldProtocolFee: []bool{false, false, false, false},
	}
	ex, err := json.Marshal(extra)
	require.NoError(t, err)
	st, err := json.Marshal(composablestable.StaticExtra{PoolID: csBpt + "000000000000000000000001", PoolTypeVer: 5,
		BptIndex: 0, Vault: "0xba12222222228d8ba445958a75a0704d566bf2c8"})
	require.NoError(t, err)
	ep := entity.Pool{Address: csBpt, Exchange: composablestable.DexType, Type: composablestable.DexType,
		Extra: string(ex), StaticExtra: string(st), Reserves: []string{"2596148429267353763156769271943231",
			"20405000000000000000000", "10406089385", "20404838434804858833196"}}
	for _, tok := range []string{csBpt, csTok1, csUsdc, csTok3} {
		ep.Tokens = append(ep.Tokens, &entity.PoolToken{Address: tok, Swappable: true})
	}
	sim, err := composablestable.NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

func csE(n int64, dec int) *big.Int {
	return new(big.Int).Mul(big.NewInt(n), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(dec)), nil))
}

// Swaps through a composable-stable base pool write the base pool's reserves: a clone must carry its own base pools.
func TestCloneStateIsolatedCopyNestedWrittenBase(t *testing.T) {
	base := newCSBase(t)
	before := slices.Clone(base.GetReserves())
	main := newCloneTestPool(t, "0x00000000000000000000000000000000000000f4", "Stable", 2,
		[]string{csBpt, cloneTokC}, []*big.Int{cloneE18(10_000), cloneE18(10_000)},
		map[string][]string{csBpt: {csTok1, csUsdc, csTok3}}, map[string]pool.IPoolSimulator{csBpt: base})
	require.Len(t, main.basePools, 1)
	testutil.TestCloneIsolation(t, main, []testutil.CloneSwap{
		{TokenIn: csTok1, TokenOut: cloneTokC, AmountIn: csE(100, 18)}, // base -> main
		{TokenIn: cloneTokC, TokenOut: csUsdc, AmountIn: csE(50, 18)},  // main -> base
		{TokenIn: csTok3, TokenOut: cloneTokC, AmountIn: csE(30, 18)},  // base -> main
	})
	// The check leaves main with the swaps applied: they must have reached the base pool, or this test proves nothing.
	require.NotEqual(t, before, base.GetReserves(), "the swaps did not write the base pool")
}
