package angletransmuter

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	r3Transmuter = "0x6efeddf9269c3683ba516cb0e2124fe335f262a2"
	r3Susde      = "0x9d39a5de30e57443bff2a8307a4256c8797a3497"
	r3Usdp       = "0x9b3a8f7cec208e247d97dee13313690977e24459"
)

// r3Collateral mirrors the verified Ethereum sUSDe rail at block 26589900 (Sourcify facet
// 0x6c58bD89F3a50A97AE39136d4044b70034CfCE24). mintLive toggles the flag the fork override set
// so the mint pricing path can be exercised against on-chain quoteIn pins.
func r3Collateral(mintLive bool) CollateralState {
	return CollateralState{
		IsBurnLive:                true,
		IsMintLive:                mintLive,
		Balance:                   setUInt("28275925196538917881392"),
		NormalizedStables:         setUInt("34723048878726564693087"),
		StablecoinsFromCollateral: setUInt("34723048878726564693087"),
		StablecoinsIssued:         setUInt("34723048878726564693087"),
		StablecoinCap:             setUInt("3500000000000000000000000"),
		Fees: Fees{
			XFeeMint: []*uint256.Int{uint256.NewInt(0), uint256.NewInt(940_000_000), uint256.NewInt(950_000_000)},
			YFeeMint: []*uint256.Int{uint256.NewInt(0), uint256.NewInt(0), setUInt("999999999999")},
			XFeeBurn: []*uint256.Int{uint256.NewInt(1_000_000_000), uint256.NewInt(210_000_000), uint256.NewInt(200_000_000)},
			YFeeBurn: []*uint256.Int{uint256.NewInt(500_000), uint256.NewInt(500_000), uint256.NewInt(999_000_000)},
		},
		Config: Oracle{
			OracleType: MAX,
			TargetType: MAX,
			OracleFeed: OracleFeed{Max: setUInt("1262229540000000000")},
			TargetFeed: OracleFeed{Max: setUInt("1261969320000000000")},
			Hyperparameters: Hyperparameters{
				UserDeviation:      uint256.NewInt(0),
				BurnRatioDeviation: setUInt("500000000000000"),
			},
		},
	}
}

func r3Simulator(t *testing.T, mintLive bool) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(Extra{Transmuter: TransmuterState{
		TotalStablecoinIssued: setUInt("162985279892224952533950"),
		Collaterals:           map[string]CollateralState{r3Susde: r3Collateral(mintLive)},
	}})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  r3Transmuter,
		Exchange: string(valueobject.ExchangeParallelParallelizer),
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: r3Susde, Decimals: 18},
			{Address: r3Usdp, Decimals: 18},
		},
		Reserves:    []string{"28275925196538917881392", defaultReserve},
		BlockNumber: 26589900,
		Extra:       string(extra),
	})
	require.NoError(t, err)
	return sim
}

func r3BurnParams(amount string) pool.CalcAmountOutParams {
	return pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r3Usdp, Amount: setUInt(amount).ToBig()},
		TokenOut:      r3Susde,
	}
}

// A1: a burn must drift the per-collateral exposure exactly as Swapper.sol:302-307 decrements
// collatInfo.normalizedStables and ts.normalizedStables. Pins are anvil fork quoteIn(1000 USDp)
// before and after applying the contract's post-burn storage deltas.
func TestUpdateBalanceBurnExposureDrift(t *testing.T) {
	t.Parallel()
	sim := r3Simulator(t, false)

	first, err := sim.CalcAmountOut(r3BurnParams("1000000000000000000000"))
	require.NoError(t, err)
	require.Equal(t, "764886309417391092639", first.TokenAmountOut.Amount.String())

	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: r3Usdp, Amount: setUInt("1000000000000000000000").ToBig()},
		TokenAmountOut: *first.TokenAmountOut,
		Fee:            *first.Fee,
	})

	second, err := sim.CalcAmountOut(r3BurnParams("1000000000000000000000"))
	require.NoError(t, err)
	assert.Equal(t, "451967935245755696701", second.TokenAmountOut.Amount.String(),
		"post-burn quote must match on-chain quoteIn after normalizedStables drift")
}

// A1: UpdateBalance on a clone must not mutate the original (deep-copy of the issuance pointers).
func TestCloneStateIsolation(t *testing.T) {
	t.Parallel()
	sim := r3Simulator(t, false)
	testutil.TestCloneState(t, sim, r3BurnParams("1000000000000000000000"), nil)
}

// A2: mint mid-fee sqrt rounds up (Swapper.sol:543) then /2 floors (:545); ac4 uses Ceil (:533-535).
// Pins are anvil fork quoteIn with isMintLive=1 at block 26589900.
func TestMintExactInputCeilRounding(t *testing.T) {
	t.Parallel()
	sim := r3Simulator(t, true)
	testutil.TestCalcAmountOut(t, sim, map[int]map[int]map[string]string{
		0: {1: {
			"1565791266346117018238684": "1975414362896879275556032",
			"1578791266346117018238684": "1978201273095188839835914",
		}},
	})
}

// A3: burn exact-output inversion rounds up (Swapper.sol _invertFeeBurn:752,754). Pins are anvil
// fork quoteOut(collateral amount) for the sUSDe rail at block 26589900.
func TestBurnExactOutputCeilRounding(t *testing.T) {
	t.Parallel()
	collat := r3Collateral(false)
	other := setUInt("128262231013498387840863")
	total := setUInt("162985279892224952533950")
	oracle := setUInt("1262229540000000000")
	ratio := newBASE18()
	collat.StablecoinsIssued = new(uint256.Int).Sub(total, other)
	ts := &TransmuterState{TotalStablecoinIssued: total}

	for _, tc := range []struct{ out, in string }{
		{"764886309417391092639", "999999999999999999998"},
		{"1301626674616625027591", "2657491125351967732869"},
		{"1000000000000000000000", "1415477633907929676482"},
		{"1301626674616625027592", "2657491125351967732871"},
	} {
		got, err := _quoteBurnExactOutput(
			oracle,
			ratio,
			setUInt(tc.out),
			&collat,
			ts,
		)
		require.NoError(t, err)
		assert.Equal(t, tc.in, got.String(), "quoteOut(%s)", tc.out)
	}
}

// A5: with zero total issuance the deployed facet early-returns the flat yFee[0]
// (Swapper.sol:446-448). Mint yFeeMint[0]=0 -> amountOut == oracle*amountIn/1e18.
// Pin is anvil fork quoteIn(1 sUSDe) with ts.normalizedStables forced to 0.
func TestZeroIssuanceMintEarlyReturn(t *testing.T) {
	t.Parallel()
	sim := r3Simulator(t, true)
	sim.Transmuter.TotalStablecoinIssued = uint256.NewInt(0)
	collat := sim.Transmuter.Collaterals[r3Susde]
	collat.NormalizedStables = uint256.NewInt(0)
	collat.StablecoinsIssued = uint256.NewInt(0)
	collat.StablecoinsFromCollateral = uint256.NewInt(0)
	sim.Transmuter.Collaterals[r3Susde] = collat

	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: r3Susde, Amount: setUInt("1000000000000000000").ToBig()},
		TokenOut:      r3Usdp,
	})
	require.NoError(t, err)
	assert.Equal(t, "1261969320000000000", res.TokenAmountOut.Amount.String())
}

// Burn of the entire issued supply reverts on-chain with CannotBurnAllStableIssued
// (Swapper.sol:303); quote-time must reject it too. Single-collateral rail with a flat fee so the
// quote reaches checkAmounts: collateral issuance == total issuance, burn amountIn == total.
func TestCannotBurnAllStableIssued(t *testing.T) {
	t.Parallel()
	extra, err := json.Marshal(Extra{Transmuter: TransmuterState{
		TotalStablecoinIssued: setUInt("1000000000000000000000"),
		Collaterals: map[string]CollateralState{r3Susde: {
			IsBurnLive:                true,
			Balance:                   setUInt("1000000000000000000000000"),
			NormalizedStables:         setUInt("1000000000000000000000"),
			StablecoinsIssued:         setUInt("1000000000000000000000"),
			StablecoinsFromCollateral: setUInt("1000000000000000000000"),
			Fees: Fees{
				XFeeBurn: []*uint256.Int{uint256.NewInt(1_000_000_000)},
				YFeeBurn: []*uint256.Int{uint256.NewInt(0)},
			},
			Config: Oracle{
				OracleType: MAX, TargetType: MAX,
				OracleFeed: OracleFeed{Max: newBASE18()},
				TargetFeed: OracleFeed{Max: newBASE18()},
				Hyperparameters: Hyperparameters{
					UserDeviation: uint256.NewInt(0), BurnRatioDeviation: uint256.NewInt(0),
				},
			},
		}},
	}})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address: r3Transmuter, Exchange: string(valueobject.ExchangeParallelParallelizer), Type: DexType,
		Tokens:   []*entity.PoolToken{{Address: r3Susde, Decimals: 18}, {Address: r3Usdp, Decimals: 18}},
		Reserves: []string{"1000000000000000000000000", defaultReserve},
		Extra:    string(extra),
	})
	require.NoError(t, err)
	_, err = sim.CalcAmountOut(r3BurnParams("1000000000000000000000"))
	assert.ErrorIs(t, err, ErrCannotBurnAllStableIssued)
}
