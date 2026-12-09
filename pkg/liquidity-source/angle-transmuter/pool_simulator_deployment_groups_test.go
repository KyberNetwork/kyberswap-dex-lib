package angletransmuter

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	utilabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	r7Transmuter = "0x222222fd79264bbe280b4986f6fefbc3524d0137"
	r7Collat     = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	r7Stable     = "0x9b3a8f7cec208e247d97dee13313690977e24459"
)

// r7State builds a minimal tracked state: 18-decimal collateral, flat zero fees, STABLE/STABLE
// oracle (price 1e18), normalizer 1e27 unless overridden.
func r7State(isAngle bool) TransmuterState {
	return TransmuterState{
		IsAngle:               isAngle,
		Normalizer:            new(uint256.Int).Set(BASE_27),
		NormalizedStables:     uint256.MustFromDecimal("100000000000000000000"),
		TotalStablecoinIssued: uint256.MustFromDecimal("100000000000000000000"),
		Collaterals: map[string]CollateralState{
			r7Collat: {
				IsMintLive:        true,
				IsBurnLive:        true,
				Balance:           uint256.MustFromDecimal("1000000000000000000000"),
				NormalizedStables: uint256.MustFromDecimal("100000000000000000000"),
				StablecoinsIssued: uint256.MustFromDecimal("100000000000000000000"),
				// main's tracker shape: per-collateral issuance here, total in StablecoinsIssued.
				StablecoinsFromCollateral: uint256.MustFromDecimal("100000000000000000000"),
				Fees: Fees{
					XFeeMint: []*uint256.Int{uint256.NewInt(0)},
					YFeeMint: []*uint256.Int{uint256.NewInt(0)},
					XFeeBurn: []*uint256.Int{uint256.NewInt(1_000_000_000)},
					YFeeBurn: []*uint256.Int{uint256.NewInt(0)},
				},
				Config: Oracle{
					OracleType:      STABLE,
					TargetType:      STABLE,
					Hyperparameters: Hyperparameters{UserDeviation: uint256.NewInt(0), BurnRatioDeviation: uint256.NewInt(0)},
				},
			},
		},
	}
}

func r7Sim(t *testing.T, ts TransmuterState) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(Extra{Transmuter: ts})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address: r7Transmuter, Exchange: "angle-transmuter-usd", Type: DexType,
		Tokens: []*entity.PoolToken{
			{Address: r7Collat, Decimals: 18},
			{Address: r7Stable, Decimals: 18},
		},
		Reserves: []string{"0", "0"},
		Extra:    string(extra),
	})
	require.NoError(t, err)
	return sim
}

// Angle's _swap has no CannotBurnAllStableIssued guard: burning exactly all issued only underflows
// when changeAmount > ts.normalizedStables. Parallel reverts on >=.
func TestDeploymentGroupBurnAllIssuedGuardPerGroup(t *testing.T) {
	t.Parallel()
	burn := pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r7Stable, Amount: r7Big("100000000000000000000")},
		TokenOut:      r7Collat,
	}
	angle := r7Sim(t, r7State(true))
	out, err := angle.CalcAmountOut(burn)
	require.NoError(t, err)
	require.Equal(t, "100000000000000000000", out.TokenAmountOut.Amount.String())

	parallel := r7Sim(t, r7State(false))
	_, err = parallel.CalcAmountOut(burn)
	require.ErrorIs(t, err, ErrCannotBurnAllStableIssued)
}

// Angle's _checkHardCaps prices the mint output denormalized:
// amountOut + normalizedStables*normalizer/BASE_27 > cap. Parallel normalizes the delta first
// (ceil), which rejects one wei earlier when the normalizer does not divide the output.
func TestDeploymentGroupMintCapFormulaPerGroup(t *testing.T) {
	t.Parallel()
	mint := pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r7Collat, Amount: big.NewInt(51)},
		TokenOut:      r7Stable,
	}
	setup := func(isAngle bool) *PoolSimulator {
		ts := r7State(isAngle)
		ts.Normalizer = uint256.MustFromDecimal("2000000000000000000000000000") // 2x: denormalized issuance 200, ceil delta rounds up
		c := ts.Collaterals[r7Collat]
		c.NormalizedStables = uint256.NewInt(100)
		c.StablecoinCap = uint256.NewInt(251)
		ts.Collaterals[r7Collat] = c
		return r7Sim(t, ts)
	}
	// Angle: 51 + floor(100*2e27/1e27) = 251 <= 251 -> accepted.
	out, err := setup(true).CalcAmountOut(mint)
	require.NoError(t, err)
	require.Equal(t, "51", out.TokenAmountOut.Amount.String())
	// Parallel: (100 + ceil(51/2)) * 2 = 252 > 251 -> rejected.
	_, err = setup(false).CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidSwap)

	// Live arb/base Angle deployments carry cap 0: every mint reverts InvalidSwap on-chain.
	zeroCap := r7State(true)
	zc := zeroCap.Collaterals[r7Collat]
	zc.StablecoinCap = uint256.NewInt(0)
	zeroCap.Collaterals[r7Collat] = zc
	_, err = r7Sim(t, zeroCap).CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidSwap)
}

// Swapper._swap burn reverts NotWhitelisted when onlyWhitelisted > 0 and `to` is not whitelisted;
// the executor is not whitelisted. Mint has no such check.
func TestDeploymentGroupWhitelistedBurnRejected(t *testing.T) {
	t.Parallel()
	ts := r7State(true)
	collat := ts.Collaterals[r7Collat]
	collat.OnlyWhitelisted = true
	ts.Collaterals[r7Collat] = collat
	sim := r7Sim(t, ts)
	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r7Stable, Amount: big.NewInt(1e18)},
		TokenOut:      r7Collat,
	})
	require.ErrorIs(t, err, ErrNotWhitelisted)
	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r7Collat, Amount: big.NewInt(1e18)},
		TokenOut:      r7Stable,
	})
	require.NoError(t, err)
}

// Legacy snapshots (no tracked normalizer) come from main's tracker: StablecoinsIssued holds the
// TOTAL issuance (second return of getIssuedByCollateral) and StablecoinsFromCollateral the
// per-collateral issuance. Exposure must use the latter: at 10% exposure this burn sits in the
// last segment (fee >= MAX_BURN_FEE) and reverts InvalidSwap on chain; reading the total gives
// 100% exposure, segment 0 and a 0.05% quote.
func TestDeploymentGroupLegacyExposureUsesPerCollateralIssuance(t *testing.T) {
	t.Parallel()
	ts := r7State(false)
	ts.Normalizer, ts.NormalizedStables = nil, nil
	ts.TotalStablecoinIssued = uint256.MustFromDecimal("1000000000000000000000")
	collat := ts.Collaterals[r7Collat]
	collat.StablecoinsIssued = uint256.MustFromDecimal("1000000000000000000000")
	collat.StablecoinsFromCollateral = uint256.MustFromDecimal("100000000000000000000")
	collat.NormalizedStables = uint256.MustFromDecimal("777000000000000000000") // must not be read
	collat.Fees = Fees{
		XFeeMint: []*uint256.Int{uint256.NewInt(0)},
		YFeeMint: []*uint256.Int{uint256.NewInt(0)},
		XFeeBurn: []*uint256.Int{uint256.NewInt(1_000_000_000), uint256.NewInt(210_000_000), uint256.NewInt(200_000_000)},
		YFeeBurn: []*uint256.Int{uint256.NewInt(500_000), uint256.NewInt(500_000), uint256.NewInt(999_000_000)},
	}
	ts.Collaterals[r7Collat] = collat
	_, err := r7Sim(t, ts).CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r7Stable, Amount: big.NewInt(1e18)},
		TokenOut:      r7Collat,
	})
	require.ErrorIs(t, err, ErrInvalidSwap)
}

// Legacy UpdateBalance must not mix units: NormalizedStables (normalized units, unknown
// normalizer) is neither read nor written on the legacy path.
func TestDeploymentGroupLegacyUpdateBalanceKeepsNormalizedField(t *testing.T) {
	t.Parallel()
	ts := r7State(false)
	ts.Normalizer, ts.NormalizedStables = nil, nil
	sim := r7Sim(t, ts)
	before := sim.Transmuter.Collaterals[r7Collat].NormalizedStables.Dec()
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: r7Stable, Amount: big.NewInt(1e18)},
		TokenAmountOut: pool.TokenAmount{Token: r7Collat, Amount: big.NewInt(1e18)},
	})
	require.Equal(t, before, sim.Transmuter.Collaterals[r7Collat].NormalizedStables.Dec())
	require.Equal(t, "99000000000000000000", sim.Transmuter.Collaterals[r7Collat].StablecoinsFromCollateral.Dec())
}

// LibOracle.readPythFeed: getPriceNoOlderThan rejects publishTime < now - stalePeriod (a future
// publishTime passes), then price <= 0 reverts InvalidRate.
func TestDeploymentGroupPythStalenessAndPrice(t *testing.T) {
	t.Parallel()
	const publishTime = 1796715407
	ts := r7State(true)
	collat := ts.Collaterals[r7Collat]
	collat.Config = Oracle{
		OracleType:      PYTH,
		TargetType:      STABLE,
		Hyperparameters: Hyperparameters{UserDeviation: uint256.NewInt(0), BurnRatioDeviation: uint256.NewInt(0)},
		OracleFeed: OracleFeed{
			IsPyth: true,
			Pyth: &Pyth{
				FeedIds:      []string{"0x76fa85158bf14ede77087fe3ae472f66213f6ea2f5b411cb2de472794990fa5c"},
				StalePeriods: []uint32{60},
				IsMultiplied: []uint8{1},
				PythState: []PythState{{
					Price:     uint256.NewInt(100000000),
					Expo:      uint256.MustFromBig(big.NewInt(-8)),
					Timestamp: uint256.NewInt(publishTime),
				}},
			},
		},
	}
	ts.Collaterals[r7Collat] = collat
	mint := pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r7Collat, Amount: big.NewInt(1e18)},
		TokenOut:      r7Stable,
	}
	sim := r7Sim(t, ts)
	sim.quoteAt = publishTime + 60
	_, err := sim.CalcAmountOut(mint)
	require.NoError(t, err)
	sim.quoteAt = publishTime + 61
	_, err = sim.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrStalePrice)
	sim.quoteAt = publishTime - 1 // future publishTime passes getPriceNoOlderThan
	_, err = sim.CalcAmountOut(mint)
	require.NoError(t, err)

	collat.Config.OracleFeed.Pyth.PythState[0].Price = uint256.NewInt(0)
	ts.Collaterals[r7Collat] = collat
	sim = r7Sim(t, ts)
	sim.quoteAt = publishTime
	_, err = sim.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidRate)
}

func r7Responder(t *testing.T, angleSlot [32]byte) *testutil.MethodResponder {
	t.Helper()
	hyperparameters, err := HyperparametersArgument.Pack(big.NewInt(0), big.NewInt(0))
	require.NoError(t, err)
	responder := testutil.NewMethodResponder(t, transmuterABI, utilabi.Erc20ABI, storageReaderABI)
	responder.Set("getCollateralList", []common.Address{common.HexToAddress(r7Collat)}).
		Set("getCollateralInfo", CollateralInfo{
			IsMintLive: 1, IsBurnLive: 1, Decimals: 18, OnlyWhitelisted: 1,
			NormalizedStables: r7Big("100000000000000000000"),
			XFeeMint:          []uint64{0}, YFeeMint: []int64{0},
			XFeeBurn: []uint64{1_000_000_000}, YFeeBurn: []int64{0},
			ManagerData: ManagerData{SubCollaterals: []common.Address{}},
		}).
		Set("getOracle", uint8(STABLE), uint8(STABLE), []byte{}, []byte{}, hyperparameters).
		Set("getIssuedByCollateral", r7Big("100000000000000000000"), r7Big("100000000000000000000")).
		Set("getStablecoinCap", r7Big("1000000000000000000000")).
		Set("balanceOf", r7Big("1000000000000000000000")).
		Set("getTotalIssued", r7Big("100000000000000000000")).
		Set("extsload", [2][32]byte{{}, angleSlot})
	return responder
}

func r7Track(t *testing.T, node *testutil.NodeStub) entity.Pool {
	t.Helper()
	tracked, err := NewPoolTracker(&Config{Transmuter: r7Transmuter}, node.Client()).GetNewPoolState(
		t.Context(), entity.Pool{
			Address: r7Transmuter, Exchange: "angle-transmuter-usd", Type: DexType,
			Tokens:   []*entity.PoolToken{{Address: r7Stable, Decimals: 18}},
			Reserves: []string{"0"},
		}, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	return tracked
}

// Angle transmuters keep TransmuterStorage at keccak256("diamond.standard.transmuter.storage")-1;
// the Parallel slot reads 0 there. The tracker must read both positions and keep the Angle one.
func TestDeploymentGroupTrackerReadsAngleSlot(t *testing.T) {
	t.Parallel()
	var angleSlot [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(angleSlot[:16])
	r7Big("100000000000000000000").FillBytes(angleSlot[16:])
	responder := r7Responder(t, angleSlot)
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	tracked := r7Track(t, node)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.NotNil(t, extra.Transmuter.Normalizer)
	require.Equal(t, BASE_27.Dec(), extra.Transmuter.Normalizer.Dec())
	require.Equal(t, "100000000000000000000", extra.Transmuter.NormalizedStables.Dec())
	require.True(t, extra.Transmuter.IsAngle)
	require.True(t, extra.Transmuter.Collaterals[r7Collat].OnlyWhitelisted)
}

// The oracle multicall must be pinned to the block the collateral list came from.
func TestDeploymentGroupTrackerPinsOracleMulticallBlock(t *testing.T) {
	t.Parallel()
	responder := r7Responder(t, [32]byte{})
	var tags []string
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		tags = append(tags, c.Tag)
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	r7Track(t, node)
	require.Len(t, tags, 3)
	require.Equal(t, "latest", tags[0])
	require.Equal(t, hexutil.EncodeUint64(26592286), tags[1])
	require.Equal(t, hexutil.EncodeUint64(26592286), tags[2])
}

// A node that rejects code overrides must not stop pool updates: the tracker retries the oracle
// reads without the reader and falls back to the legacy (nil normalizer) path.
func TestDeploymentGroupTrackerFallsBackWhenOverridesRejected(t *testing.T) {
	t.Parallel()
	var angleSlot [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(angleSlot[:16])
	responder := r7Responder(t, angleSlot)
	readerSelector := storageReaderABI.Methods["extsload"].ID
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		if bytes.Contains(c.Data, readerSelector) {
			return nil, testutil.Revert(nil) // node rejects the code-override reader call
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	tracked := r7Track(t, node)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Nil(t, extra.Transmuter.Normalizer)
	require.Equal(t, "100000000000000000000", extra.Transmuter.TotalStablecoinIssued.Dec())
	require.True(t, extra.Transmuter.Collaterals[r7Collat].OnlyWhitelisted)
}

func r7Big(s string) *big.Int { v, _ := new(big.Int).SetString(s, 10); return v }

// Pruned or load-balanced nodes may not serve the pinned block. The tracker must retry unpinned
// instead of failing the whole refresh.
func TestDeploymentGroupTrackerFallsBackWhenPinnedBlockUnavailable(t *testing.T) {
	t.Parallel()
	responder := r7Responder(t, [32]byte{})
	var tags []string
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		tags = append(tags, c.Tag)
		if c.Tag != "latest" {
			return nil, testutil.Revert(nil) // node cannot serve the pinned historical block
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	tracked := r7Track(t, node)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Equal(t, "100000000000000000000", extra.Transmuter.TotalStablecoinIssued.Dec())
	require.Equal(t, []string{"latest", hexutil.EncodeUint64(26592286), "latest", hexutil.EncodeUint64(26592286), "latest"}, tags)
}

// _quoteFees consumes its amount across burn breakpoints; it must not shrink the caller's
// amountIn, which checkAmounts reads afterwards. Burning above the collateral's issuance
// underflows on chain (Swapper `_swap`), even when the curve's last fee is below the max.
func TestDeploymentGroupBurnAboveIssuanceAcrossBreakpointRejected(t *testing.T) {
	t.Parallel()
	ts := r7State(false)
	ts.NormalizedStables = uint256.MustFromDecimal("1000000000000000000000")
	ts.TotalStablecoinIssued = uint256.MustFromDecimal("1000000000000000000000")
	collat := ts.Collaterals[r7Collat]
	collat.NormalizedStables = uint256.MustFromDecimal("100000000000000000000")
	collat.StablecoinsIssued = uint256.MustFromDecimal("1000000000000000000000")
	collat.StablecoinsFromCollateral = uint256.MustFromDecimal("100000000000000000000")
	collat.Fees.XFeeBurn = []*uint256.Int{uint256.NewInt(1_000_000_000), uint256.NewInt(50_000_000)}
	collat.Fees.YFeeBurn = []*uint256.Int{uint256.NewInt(0), uint256.NewInt(10_000_000)}
	ts.Collaterals[r7Collat] = collat
	amt, _ := new(big.Int).SetString("100000000000000000001", 10)
	_, err := r7Sim(t, ts).CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r7Stable, Amount: amt},
		TokenOut:      r7Collat,
	})
	require.ErrorIs(t, err, ErrInsufficientStablecoinIssued)
}

// Legacy snapshot in main's tracker shape (StablecoinsIssued = total): the burn issuance check
// and the mint cap must use the per-collateral issuance (StablecoinsFromCollateral).
func TestDeploymentGroupLegacyChecksUsePerCollateralIssuance(t *testing.T) {
	t.Parallel()
	build := func() *PoolSimulator {
		ts := r7State(false)
		ts.Normalizer, ts.NormalizedStables = nil, nil
		ts.TotalStablecoinIssued = uint256.MustFromDecimal("1000000000000000000000")
		collat := ts.Collaterals[r7Collat]
		collat.StablecoinsIssued = uint256.MustFromDecimal("1000000000000000000000")
		collat.StablecoinsFromCollateral = uint256.MustFromDecimal("100000000000000000000")
		collat.StablecoinCap = uint256.MustFromDecimal("150000000000000000000")
		ts.Collaterals[r7Collat] = collat
		return r7Sim(t, ts)
	}
	e18 := func(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1e18)) }
	// Burning above the collateral's issuance underflows on chain.
	_, err := build().CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r7Stable, Amount: e18(101)},
		TokenOut:      r7Collat,
	})
	require.ErrorIs(t, err, ErrInsufficientStablecoinIssued)
	// 100 issued + 40 minted <= cap 150: the chain accepts it.
	_, err = build().CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r7Collat, Amount: e18(40)},
		TokenOut:      r7Stable,
	})
	require.NoError(t, err)
}

// CloneState is shallow and UpdateBalance copy-on-write: a mint and a burn on a clone must
// leave the original's state untouched, on the normalizer path and on the legacy path.
func TestCloneStateUpdateBalanceLeavesOriginal(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		ts := r7State(false)
		if legacy {
			ts.Normalizer, ts.NormalizedStables = nil, nil
		}
		sim := r7Sim(t, ts)
		before, err := json.Marshal(sim.Transmuter)
		require.NoError(t, err)
		mint := pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: r7Collat, Amount: big.NewInt(1e18)},
			TokenAmountOut: pool.TokenAmount{Token: r7Stable, Amount: big.NewInt(1e18)},
		}
		burn := pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: r7Stable, Amount: big.NewInt(5e17)},
			TokenAmountOut: pool.TokenAmount{Token: r7Collat, Amount: big.NewInt(5e17)},
		}
		for _, order := range [][2]pool.UpdateBalanceParams{{mint, burn}, {burn, mint}} {
			clone := sim.CloneState().(*PoolSimulator)
			clone.UpdateBalance(order[0])
			clone.UpdateBalance(order[1])
			after, err := json.Marshal(sim.Transmuter)
			require.NoError(t, err)
			require.JSONEq(t, string(before), string(after), "legacy=%v", legacy)
			moved, err := json.Marshal(clone.Transmuter)
			require.NoError(t, err)
			require.NotEqual(t, string(before), string(moved), "legacy=%v", legacy)
		}
	}
}
