package quartzbackstop

import (
	"fmt"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	strUSDVault = "0x6a5729901430a34578f546964fce69642574b03d"
	strUSD      = "0x280839980a7ed0d7717f64125fe241012e5f5815"
	trUSD       = "0xd0580192e98ea6ceb9c7b6191ed2e27560911697"
	sUSDxVault  = "0x526873204d37cf40aca227f9b4d57293a967a0ef"
	sUSDx       = "0xeb892628d1e58bc475a6dcb7f5dbc4f591632aa4"
	usdx        = "0xa1fa7777974312f7d801a8880714a218f76233f8"

	minFace100 = `"minFace":"100000000000000000000"`

	// The strUSD vault on mainnet at block 26,598,300: no deposits.
	emptyStrUSD = `{"referenceAssets":"0","totalPendingFace":"0","idleCash":"0","epochRoom":"0",` +
		`"shareTotalAssets":"54917418201448898135541016","shareTotalSupply":"52477055686911180933703849",` +
		`"cooldownDuration":"604800","sourceOK":true}`
	// The strUSD and sUSDx vaults on a mainnet fork after an LP deposited 1,000,000 of the payout
	// asset and the deposit seasoned for 25 h (fork blocks 26,598,310 and 26,598,319), as the
	// tracker read them.
	seasonedStrUSD = `{"referenceAssets":"1000000000000000000000000","totalPendingFace":"0",` +
		`"idleCash":"1000000000000000000000000","epochRoom":"500000000000000000000000",` +
		`"shareTotalAssets":"54922789979425088611731491","shareTotalSupply":"52477055686911180933703849",` +
		`"cooldownDuration":"604800","sourceOK":true}`
	seasonedSUSDx = `{"referenceAssets":"1000000000000000000000000","totalPendingFace":"0",` +
		`"idleCash":"1000000000000000000000000","epochRoom":"500000000000000000000000",` +
		`"shareTotalAssets":"35944357340837325537710694","shareTotalSupply":"33895058302333563899951506",` +
		`"cooldownDuration":"604800","sourceOK":true}`
)

func fixturePool(vault, share, asset string, kind uint8, extra string) entity.Pool {
	return entity.Pool{
		Address:     vault,
		Exchange:    DexType,
		Type:        DexType,
		BlockNumber: 26598310,
		Reserves:    entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: share, Decimals: 18, Swappable: true},
			{Address: asset, Decimals: 18, Swappable: true},
		},
		Extra:       extra,
		StaticExtra: fmt.Sprintf(`{"kind":%d,%s}`, kind, minFace100),
	}
}

func fixtureSim(t *testing.T, vault, share, asset string, kind uint8, extra string) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: fixturePool(vault, share, asset, kind, extra)})
	require.NoError(t, err)
	return sim
}

func amt(token, dec string) pool.TokenAmt {
	return pool.TokenAmt{Token: token, Amount: *uint256.MustFromDecimal(dec)}
}

func sell(sim pool.IPoolSim, shares string) (*pool.CalcAmtOutResult, error) {
	return sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: amt(sim.GetTokens()[0], shares),
		TokenOut: sim.GetTokens()[1]})
}

// book applies a quoted sale with UpdateState, as the router does.
func book(sim pool.IPoolSim, shares string, res *pool.CalcAmtOutResult) {
	sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: amt(sim.GetTokens()[0], shares),
		TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
}

// The factory hands the simulator to the router as is: it is a uint256 IPoolSim with exact-out.
func TestRegistration(t *testing.T) {
	t.Parallel()
	sim, err := pool.FactoryPoolSim(DexType)(pool.FactoryParams{
		EntityPool: fixturePool(strUSDVault, strUSD, trUSD, kindCooldown, seasonedStrUSD)})
	require.NoError(t, err)
	require.IsType(t, &PoolSimulator{}, sim)
	require.Contains(t, pool.CanCalcAmountIn, DexType)
}

// While the vault holds no seasoned deposit (all three on mainnet at publication), nothing quotes
// and nothing panics.
func TestPoolSimulator_EmptyVault(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t, strUSDVault, strUSD, trUSD, kindCooldown, emptyStrUSD)
	for _, shares := range []string{"0", "1", "1000000000000000000000", "1000000000000000000000000000",
		"115792089237316195423570985008687907853269984665640564039457584007913129639935"} {
		result, err := sell(sim, shares)
		require.Error(t, err, shares)
		require.Nil(t, result)
	}
	_, err := sell(sim, "1000000000000000000000")
	require.ErrorIs(t, err, ErrNoLiquidity)
	_, err = sim.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: amt(trUSD, "1000000000000000000000"), TokenIn: strUSD})
	require.ErrorIs(t, err, ErrNoLiquidity)
	require.Equal(t, []uint256.Int{{}, {}}, sim.GetReserves())

	// A pool listed and never tracked quotes nothing either.
	untracked := fixtureSim(t, strUSDVault, strUSD, trUSD, kindCooldown, "{}")
	_, err = sell(untracked, "1000000000000000000000")
	require.ErrorIs(t, err, ErrNoLiquidity)
}

// Small, medium and large sales into a seasoned vault, each from the same state (no utilization),
// and the refusals around them. The small sale is the fork's first sale (quoteInstantExit and
// instantExit paid it); the others are the curve at zero utilization, which TestForkExactness
// checks against the chain at every size.
func TestPoolSimulator_CalcAmtOut(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmtOutIPoolSim(t, fixtureSim(t, strUSDVault, strUSD, trUSD, kindCooldown, seasonedStrUSD),
		map[int]map[int]map[string]string{
			0: {1: {
				"47773479557912009847":     "", // face 50, below MIN_FACE
				"955469591158240196938":    "996495666666666666666",
				"57328175469494411816265":  "59774399999999999999999",  // face 60,000: 35 bp + 65 bp * 6 % / 75 % / 2
				"171984526408483235448793": "179229599999999999999999", // face 180,000
				"238867397789560049234434": "",                         // single-buy cap
			}},
			1: {0: {"1000000000000000000000": ""}}, // payout asset -> share token does not exist
		})
}

// Sales on the fork, in order, each booked with UpdateState before the next: the second and later
// quotes are the vault's own later quotes, and an empty value is a sale the vault refused (below
// MIN_FACE, single-buy cap, epoch cap).
func TestPoolSimulator_Sequence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		sim   *PoolSimulator
		sales [][2]string
	}{
		{"strUSD", fixtureSim(t, strUSDVault, strUSD, trUSD, kindCooldown, seasonedStrUSD), [][2]string{
			{"47773479557912009847", ""},
			{"955469591158240196938", "996495666666666666666"},
			{"57328175469494411816265", "59773879999999999999999"},
			{"238867397789560049234434", ""},
			{"171984526408483235448793", "179134439999999999999999"},
			{"171984526408483235448793", "178853639999999999999999"},
			{"95546959115824019693774", ""},
			{"66882871381076813785642", "69478359999999999999999"},
		}},
		{"sUSDx", fixtureSim(t, sUSDxVault, sUSDx, usdx, kindAxis, seasonedSUSDx), [][2]string{
			{"47149345279605960097", ""},
			{"942986905592119201934", "996495666666666666666"},
			{"56579214335527152116009", "59773880000000000000000"},
			{"235746726398029800483369", ""},
			{"169737643006581456348026", "179134440000000000000000"},
			{"169737643006581456348026", "178853640000000000000000"},
			{"94298690559211920193348", ""},
			{"66009083391448344135344", "69478360000000000000000"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sim := tc.sim.CloneState()
			for _, sale := range tc.sales {
				res, err := sell(sim, sale[0])
				if sale[1] == "" {
					require.Error(t, err, sale[0])
					continue
				}
				require.NoError(t, err, sale[0])
				require.Equal(t, sale[1], res.TokenAmountOut.Amount.Dec(), sale[0])
				book(sim, sale[0], res)
			}
		})
	}
}

// UpdateState books exactly what instantExit moves: idle cash and the epoch room fall by the
// payout, utilization rises by the face, and the share token loses the face and the shares.
func TestPoolSimulator_UpdateState(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t, strUSDVault, strUSD, trUSD, kindCooldown, seasonedStrUSD)
	const shares = "57328175469494411816265"
	res, err := sell(sim, shares)
	require.NoError(t, err)
	face := res.SwapInfo.(SwapInfo).Face
	require.Equal(t, "60000000000000000000001", face.Dec())
	book(sim, shares, res)
	require.Equal(t, "1000000000000000000000000", sim.ReferenceAssets.Dec())
	require.Equal(t, face.Dec(), sim.TotalPendingFace.Dec())
	require.Equal(t, "940225600000000000000001", sim.IdleCash.Dec())
	require.Equal(t, "440225600000000000000001", sim.EpochRoom.Dec())
	require.Equal(t, "54862789979425088611731490", sim.ShareTotalAssets.Dec())
	require.Equal(t, "52419727511441686521887584", sim.ShareTotalSupply.Dec())

	// A SwapInfo of another source is ignored.
	before := sim.Extra
	sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: amt(strUSD, shares), SwapInfo: struct{}{}})
	require.Equal(t, before, sim.Extra)
}

func TestPoolSimulator_Errors(t *testing.T) {
	t.Parallel()
	seasoned := fixtureSim(t, strUSDVault, strUSD, trUSD, kindCooldown, seasonedStrUSD)
	with := func(change func(*PoolSimulator)) *PoolSimulator {
		sim := seasoned.CloneState().(*PoolSimulator)
		change(sim)
		return sim
	}
	for _, tc := range []struct {
		name   string
		sim    *PoolSimulator
		shares string
		err    error
	}{
		{"zero", seasoned, "0", ErrZeroAmount},
		{"min face", seasoned, "47773479557912009847", ErrFaceTooSmall},
		{"single-buy cap", seasoned, "238867397789560049234434", ErrSingleBuyCap},
		{"utilization cap", seasoned, "1000000000000000000000000", ErrUtilizationCap},
		{"uint128 face", seasoned, "500000000000000000000000000000000000000", ErrFaceTooLarge},
		{"epoch cap", with(func(s *PoolSimulator) { s.EpochRoom = uint256.NewInt(1) }),
			"955469591158240196938", ErrEpochCap},
		{"idle cash", with(func(s *PoolSimulator) { s.IdleCash = uint256.NewInt(1) }),
			"955469591158240196938", ErrInsufficientIdle},
		{"no liquidity", with(func(s *PoolSimulator) { s.ReferenceAssets = new(uint256.Int) }),
			"955469591158240196938", ErrNoLiquidity},
		{"no tenor", with(func(s *PoolSimulator) { s.CooldownDuration = new(uint256.Int) }),
			"955469591158240196938", ErrTenor},
		{"tenor above MAX_TENOR", with(func(s *PoolSimulator) { s.CooldownDuration = uint256.NewInt(8*24*3600 + 1) }),
			"955469591158240196938", ErrTenor},
		{"source preview differs", with(func(s *PoolSimulator) { s.SourceOK = false }),
			"955469591158240196938", ErrSourceUnavailable},
		{"utilization reached", with(func(s *PoolSimulator) { s.TotalPendingFace = uint256.MustFromDecimal("900000000000000000000000") }),
			"955469591158240196938", ErrUtilizationCap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := sell(tc.sim, tc.shares)
			require.ErrorIs(t, err, tc.err)
			require.Nil(t, res)
		})
	}

	// Below MIN_FACE a larger sale may succeed: the router sees the shared sentinel.
	_, err := sell(seasoned, "47773479557912009847")
	require.ErrorIs(t, err, pool.ErrSwapAmountBelowMin)

	// Only share token -> payout asset, in both directions of the API.
	_, err = seasoned.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: amt(trUSD, "1000000000000000000000"),
		TokenOut: strUSD})
	require.ErrorIs(t, err, ErrUnsupportedSwap)
	_, err = seasoned.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: amt(strUSD, "1000000000000000000000"),
		TokenIn: trUSD})
	require.ErrorIs(t, err, ErrUnsupportedSwap)
	_, err = seasoned.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: amt(trUSD, "0"), TokenIn: strUSD})
	require.ErrorIs(t, err, ErrZeroAmount)
	require.Equal(t, []string{trUSD}, seasoned.CanSwapFrom(strUSD))
	require.Empty(t, seasoned.CanSwapFrom(trUSD))
	require.Equal(t, []string{strUSD}, seasoned.CanSwapTo(trUSD))
	require.Empty(t, seasoned.CanSwapTo(strUSD))
}

// The executor calls the adapter with data = abi.encode(vault) and the vault is the spender.
func TestPoolSimulator_MetaInfo(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t, strUSDVault, strUSD, trUSD, kindCooldown, seasonedStrUSD)
	require.Equal(t, PoolMeta{BlockNumber: 26598310, Vault: strUSDVault, ApprovalAddress: strUSDVault},
		sim.GetMetaInfo(strUSD, trUSD))
	require.Equal(t, strUSDVault, sim.GetApprovalAddress(strUSD, trUSD))
	require.Equal(t, int64(gasCooldown), sim.Gas)
	require.Equal(t, int64(gasAxis), fixtureSim(t, sUSDxVault, sUSDx, usdx, kindAxis, seasonedSUSDx).Gas)
	// The reserves are the largest sale the vault takes: the single-buy cap, 200,000 of the asset.
	require.Equal(t, []uint256.Int{*uint256.MustFromDecimal("191093918231648039387547"),
		*uint256.MustFromDecimal("200000000000000000000000")}, sim.GetReserves())
}

// CalcAmtIn is the inverse of CalcAmtOut: the fewest shares that pay at least the amount out, and
// above the largest sale that sale plus the rest as remaining.
func TestPoolSimulator_CalcAmtIn(t *testing.T) {
	t.Parallel()
	for _, sim := range []*PoolSimulator{
		fixtureSim(t, strUSDVault, strUSD, trUSD, kindCooldown, seasonedStrUSD),
		fixtureSim(t, sUSDxVault, sUSDx, usdx, kindAxis, seasonedSUSDx),
	} {
		share, asset := sim.Info.Tokens[0], sim.Info.Tokens[1]
		for _, want := range []string{"1", "99650000000000000000", "996495666666666666666", "59773879999999999999999",
			"123456789012345678901234", "199999999999999999999999"} {
			res, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: amt(asset, want), TokenIn: share})
			require.NoError(t, err, want)
			require.Nil(t, res.RemainingTokenAmountOut, want)
			in := res.TokenAmountIn.Amount
			out, err := sell(sim, in.Dec())
			require.NoError(t, err, want)
			require.False(t, out.TokenAmountOut.Amount.Lt(uint256.MustFromDecimal(want)), want)
			require.Equal(t, out.SwapInfo, res.SwapInfo, want)
			less := new(uint256.Int).SubUint64(&in, 1)
			if fewer, err := sell(sim, less.Dec()); err == nil {
				require.True(t, fewer.TokenAmountOut.Amount.Lt(uint256.MustFromDecimal(want)), want)
			}
		}

		// Above the largest sale (single-buy cap 200,000): that sale, and the rest as remaining.
		res, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: amt(asset, "300000000000000000000000"),
			TokenIn: share})
		require.NoError(t, err)
		require.NotNil(t, res.RemainingTokenAmountOut)
		out, err := sell(sim, res.TokenAmountIn.Amount.Dec())
		require.NoError(t, err)
		var filled uint256.Int
		filled.Add(&out.TokenAmountOut.Amount, &res.RemainingTokenAmountOut.Amount)
		require.Equal(t, "300000000000000000000000", filled.Dec())
		_, err = sell(sim, new(uint256.Int).AddUint64(&res.TokenAmountIn.Amount, 1).Dec())
		require.Error(t, err)
	}
}

// UpdateState on a clone leaves the original as it was, also with clones changing on other
// goroutines.
func TestPoolSimulator_CloneState(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t, strUSDVault, strUSD, trUSD, kindCooldown, seasonedStrUSD)
	testutil.TestCloneStateIPoolSim(t, sim, pool.CalcAmtOutParams{
		TokenAmountIn: amt(strUSD, "57328175469494411816265"), TokenOut: trUSD})

	sales := func(t testing.TB, s pool.IPoolSim) {
		for _, shares := range []string{"171984526408483235448793", "171984526408483235448793", "66882871381076813785642"} {
			res, err := sell(s, shares)
			if err != nil {
				t.Error(err)
				return
			}
			book(s, shares, res)
		}
	}
	testutil.TestCloneIsolationU256(t, sim, map[string]testutil.CloneOpU256{"three sales": sales})

	// The clone shares no integer the sales write.
	clone := sim.CloneState().(*PoolSimulator)
	sales(t, clone)
	for _, pair := range [][2]*uint256.Int{{sim.TotalPendingFace, clone.TotalPendingFace},
		{sim.IdleCash, clone.IdleCash}, {sim.EpochRoom, clone.EpochRoom},
		{sim.ShareTotalAssets, clone.ShareTotalAssets}, {sim.ShareTotalSupply, clone.ShareTotalSupply}} {
		require.NotSame(t, pair[0], pair[1])
	}
	require.Equal(t, "1000000000000000000000000", sim.IdleCash.Dec())
}
