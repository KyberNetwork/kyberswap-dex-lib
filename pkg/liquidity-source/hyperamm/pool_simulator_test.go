package hyperamm

import (
	"context"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// newTestSimulator creates a PoolSimulator with the given parameters for unit testing.
//
// token0 is assumed to be an 18-decimal token (e.g., HYPE/ETH) and token1 is
// a 6-decimal stablecoin (e.g., USDC).
//
// Pricing example (price = 2000 USDC per token0):
//
//	fairPrice0To1 = 2_000_000_000   (2e9)
//	  → formula: amountOut = amountIn * fairPrice / 1e18
//	  → 1 token0 (1e18 wei) gives 1e18 * 2e9 / 1e18 = 2e9 USDC wei = 2000 USDC
//
//	fairPrice1To0 = 500_000_000_000_000_000_000_000_000  (5e26)
//	  → 1 USDC (1e6 wei) gives 1e6 * 5e26 / 1e18 = 5e14 token0 wei ≈ 0.0005 token0
func newTestSimulator(
	fairPrice0To1, fairPrice1To0 string,
	refFee0To1, refFee1To0 uint64,
	reserve0, reserve1 string,
	isPaused bool,
) *PoolSimulator {
	token0 := "0x0000000000000000000000000000000000000001"
	token1 := "0x0000000000000000000000000000000000000002"
	swapFeeModule := "0x0000000000000000000000000000000000000003"

	extraB, _ := json.Marshal(Extra{
		FairPriceFrom: [2]*uint256.Int{
			uint256.MustFromDecimal(fairPrice0To1),
			uint256.MustFromDecimal(fairPrice1To0),
		},
		RefFeeFrom: [2]uint64{refFee0To1, refFee1To0},
		FeeSamples: [2][]FeeSample{
			{{Amount: new(uint256.Int), FeeBps: refFee0To1}},
			{{Amount: new(uint256.Int), FeeBps: refFee1To0}},
		},
		IsPaused: isPaused,
	})
	staticExtraB, _ := json.Marshal(StaticExtra{
		SwapFeeModule: swapFeeModule,
	})

	ep := entity.Pool{
		Address:     "0x0000000000000000000000000000000000000004",
		Exchange:    DexType,
		Type:        DexType,
		Reserves:    []string{reserve0, reserve1},
		Tokens:      []*entity.PoolToken{{Address: token0, Decimals: 18, Swappable: true}, {Address: token1, Decimals: 18, Swappable: true}},
		Extra:       string(extraB),
		StaticExtra: string(staticExtraB),
	}

	sim, err := NewPoolSimulator(poolpkg.FactoryParams{EntityPool: ep})
	if err != nil {
		panic(err)
	}
	return sim
}

// ── Unit tests ──────────────────────────────────────────────────────────────

// TestPoolSimulator_CalcAmountOut tests basic swap quoting in both directions
// with a fixed oracle price and a flat fee curve (a single amount-0 sample, so
// the reference fee applies to every amount).
//
// The simulator formula (both token decimals = 18, so precision = 1e18):
//
//	amountInAfterFee = amountIn * 10000 / (10000 + feeBps)
//	0→1: amountOut = amountInAfterFee * precision / fairPrice0To1
//	1→0: amountOut = amountInAfterFee * fairPrice1To0 / precision
//
// With fp01 = fp10 = 5e26 and fee = 30 bps:
//
//	0→1: floor(1e18 * 10000 / 10030) * 1e18 / 5e26 = 1_994_017_946
//	1→0: floor(1e6 * 10000 / 10030) * 5e26 / 1e18 = 498_504_000_000_000
func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()

	// Both fair prices set to 5e26 so the simulator's actual formulas give
	// the expected outputs (see function comment above).
	fp01 := "500000000000000000000000000"
	fp10 := "500000000000000000000000000"

	// Large reserves: enough to cover any test swap.
	reserve0 := "10000000000000000000000" // 1e22
	reserve1 := "20000000000000"          // 2e13

	ps := newTestSimulator(fp01, fp10, 30, 30, reserve0, reserve1, false)

	testutil.TestCalcAmountOut(t, ps, map[int]map[int]map[string]string{
		// token0 → token1
		//   amountInAfterFee = floor(1e18 * 10000 / 10030) = 997_008_973_080_757_726
		//   amountOut        = 997_008_973_080_757_726 * 1e18 / 5e26 = 1_994_017_946
		0: {1: {
			"1000000000000000000":  "1994017946",
			"10000000000000000000": "19940179461",
		}},
		// token1 → token0
		//   amountInAfterFee = floor(1e6 * 10000 / 10030) = 997_008
		//   amountOut        = 997_008 * 5e26 / 1e18 = 498_504_000_000_000
		1: {0: {
			"1000000":    "498504000000000",
			"1000000000": "498504486500000000",
		}},
	})
}

func TestPoolSimulator_CalcAmountOut_Paused(t *testing.T) {
	t.Parallel()
	// NewPoolSimulator returns ErrPoolPaused when the pool is paused;
	// the simulator cannot be constructed at all.
	extraB, _ := json.Marshal(Extra{
		FairPriceFrom: [2]*uint256.Int{
			uint256.MustFromDecimal("500000000000000000000000000"),
			uint256.MustFromDecimal("500000000000000000000000000"),
		},
		RefFeeFrom: [2]uint64{30, 30},
		IsPaused:   true,
	})
	staticExtraB, _ := json.Marshal(StaticExtra{
		SwapFeeModule: "0x0000000000000000000000000000000000000003",
	})
	ep := entity.Pool{
		Address:  "0x0000000000000000000000000000000000000004",
		Exchange: DexType,
		Type:     DexType,
		Reserves: []string{"10000000000000000000000", "20000000000000"},
		Tokens: []*entity.PoolToken{
			{Address: "0x0000000000000000000000000000000000000001", Decimals: 18, Swappable: true},
			{Address: "0x0000000000000000000000000000000000000002", Decimals: 18, Swappable: true},
		},
		Extra:       string(extraB),
		StaticExtra: string(staticExtraB),
	}
	_, err := NewPoolSimulator(poolpkg.FactoryParams{EntityPool: ep})
	assert.EqualError(t, err, ErrPoolPaused.Error())
}

// A pool whose state hasn't been refreshed within MaxAge must not be quoted during route finding:
// its tracker keeps failing (e.g. the fee module's oracle reverts with Pyth StalePrice, so every
// swap reverts too) and only the last priced snapshot is left. Indexing still builds it.
func TestNewPoolSimulator_StaleCheck(t *testing.T) {
	t.Parallel()
	extraB, _ := json.Marshal(Extra{
		FairPriceFrom: [2]*uint256.Int{
			uint256.MustFromDecimal("500000000000000000000000000"),
			uint256.MustFromDecimal("500000000000000000000000000"),
		},
		RefFeeFrom: [2]uint64{30, 30},
	})
	now := time.Now()
	for name, tc := range map[string]struct {
		staleCheck bool
		updatedAt  time.Time
		err        error
	}{
		"route finding, fresh": {staleCheck: true, updatedAt: now},
		"route finding, stale": {staleCheck: true, updatedAt: now.Add(-MaxAge - time.Second), err: ErrStale},
		"indexing, stale":      {staleCheck: false, updatedAt: now.Add(-MaxAge - time.Second)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewPoolSimulator(poolpkg.FactoryParams{
				EntityPool: entity.Pool{
					Address:  "0x0000000000000000000000000000000000000004",
					Exchange: DexType,
					Type:     DexType,
					Reserves: []string{"10000000000000000000000", "20000000000000"},
					Tokens: []*entity.PoolToken{
						{Address: "0x0000000000000000000000000000000000000001", Decimals: 18, Swappable: true},
						{Address: "0x0000000000000000000000000000000000000002", Decimals: 18, Swappable: true},
					},
					Extra:       string(extraB),
					StaticExtra: `{"s":"0x0000000000000000000000000000000000000003"}`,
					Timestamp:   tc.updatedAt.Unix(),
				},
				Opts: poolpkg.FactoryOpts{StaleCheck: tc.staleCheck},
			})
			require.ErrorIs(t, err, tc.err)
		})
	}
}

// Unset (zero) decimals would mis-scale the price precision; the simulator must
// refuse to build. The tracker does NOT error on zero decimals (pool-service
// fills them after the refresh), so this is the only gate.
func TestNewPoolSimulator_ZeroDecimals(t *testing.T) {
	t.Parallel()
	extraB, _ := json.Marshal(Extra{
		FairPriceFrom: [2]*uint256.Int{
			uint256.MustFromDecimal("500000000000000000000000000"),
			uint256.MustFromDecimal("500000000000000000000000000"),
		},
		RefFeeFrom: [2]uint64{30, 30},
	})
	for name, dec := range map[string][2]uint8{
		"token0": {0, 18},
		"token1": {18, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := NewPoolSimulator(poolpkg.FactoryParams{EntityPool: entity.Pool{
				Address:  "0x0000000000000000000000000000000000000004",
				Exchange: DexType,
				Type:     DexType,
				Reserves: []string{"10000000000000000000000", "20000000000000"},
				Tokens: []*entity.PoolToken{
					{Address: "0x0000000000000000000000000000000000000001", Decimals: dec[0], Swappable: true},
					{Address: "0x0000000000000000000000000000000000000002", Decimals: dec[1], Swappable: true},
				},
				Extra:       string(extraB),
				StaticExtra: `{"s":"0x0000000000000000000000000000000000000003"}`,
			}})
			assert.ErrorIs(t, err, ErrZeroDecimals)
		})
	}
}

func TestPoolSimulator_CalcAmountOut_ZeroFairPrice(t *testing.T) {
	t.Parallel()
	// fairPrice0To1 = 0 → should error with ErrZeroFairPrice
	ps := newTestSimulator(
		"0", "500000000000000000000000000",
		30, 30,
		"10000000000000000000000", "20000000000000",
		false,
	)
	testutil.TestCalcAmountOut(t, ps, map[int]map[int]map[string]string{
		0: {1: {"1000000000000000000": ErrZeroFairPrice.Error()}},
	})
}

func TestPoolSimulator_CalcAmountOut_InsufficientReserve(t *testing.T) {
	t.Parallel()
	// Very small reserve1 so even a tiny swap exceeds it.
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 30,
		"10000000000000000000000", "100", // only 100 wei of token1
		false,
	)
	testutil.TestCalcAmountOut(t, ps, map[int]map[int]map[string]string{
		// Swapping 1 token0 yields 1994017946 token1 wei, reserve1 = 100
		0: {1: {"1000000000000000000": ErrInsufficientReserve.Error()}},
	})
}

func TestPoolSimulator_CalcAmountOut_FullFee(t *testing.T) {
	t.Parallel()
	// Fee = 10000 bps (100 %) → sanity guard rejects the quote with ErrZeroAmountOut
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		10000, 10000,
		"10000000000000000000000", "20000000000000",
		false,
	)
	testutil.TestCalcAmountOut(t, ps, map[int]map[int]map[string]string{
		0: {1: {"1000000000000000000": ErrZeroAmountOut.Error()}},
	})
}

// TestPoolSimulator_CloneState verifies that UpdateBalance on a clone does not
// affect the original.
func TestPoolSimulator_CloneState(t *testing.T) {
	t.Parallel()
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 30,
		"10000000000000000000000", "20000000000000",
		false,
	)
	tokens := ps.GetTokens()
	testutil.TestCloneState(t, ps, poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{
			Token:  tokens[0],
			Amount: bignumber.NewBig10("1000000000000000000"),
		},
		TokenOut: tokens[1],
	}, nil)
}

// TestPoolSimulator_UpdateBalance verifies sequential swaps correctly deplete
// reserves and that a subsequent swap exceeding the remaining reserve fails.
func TestPoolSimulator_UpdateBalance(t *testing.T) {
	t.Parallel()

	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 30,
		"10000000000000000000000", "20000000000000",
		false,
	)
	tokens := ps.GetTokens()

	// First swap: 1 token0 → should yield 1994017946 token1
	params1 := poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{
			Token:  tokens[0],
			Amount: bignumber.NewBig10("1000000000000000000"),
		},
		TokenOut: tokens[1],
	}
	result1, err := ps.CalcAmountOut(params1)
	require.NoError(t, err)
	assert.Equal(t, "1994017946", result1.TokenAmountOut.Amount.String())

	ps.UpdateBalance(poolpkg.UpdateBalanceParams{
		TokenAmountIn:  params1.TokenAmountIn,
		TokenAmountOut: *result1.TokenAmountOut,
		Fee:            *result1.Fee,
		SwapInfo:       result1.SwapInfo,
	})

	// Verify: swap an amount that requires more reserve1 than is now available.
	// reserve1 after = 20000000000000 - 1994017946 = 19998005982054
	// Requesting a huge swap that clearly exceeds remaining reserve1.
	hugeIn, ok := new(big.Int).SetString("100000000000000000000000", 10) // 100k token0
	require.True(t, ok)
	params2 := poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tokens[0], Amount: hugeIn},
		TokenOut:      tokens[1],
	}
	_, err = ps.CalcAmountOut(params2)
	assert.ErrorIs(t, err, ErrInsufficientReserve)
}

// TestPoolSimulator_UpdateBalance_LensSemantics pins the reserve update to what
// the lens reports after a real swap (measured at block 53421290):
// token0 input is credited net of fee (the lens never credits the fee part),
// token1 input is never credited (the async HyperCore hedge may not grow the
// token1 inventory at all), and the output side is debited by the exact output.
func TestPoolSimulator_UpdateBalance_LensSemantics(t *testing.T) {
	t.Parallel()

	swap := func(ps *PoolSimulator, in, out int, amt string) {
		t.Helper()
		tokens := ps.GetTokens()
		params := poolpkg.CalcAmountOutParams{
			TokenAmountIn: poolpkg.TokenAmount{Token: tokens[in], Amount: bignumber.NewBig10(amt)},
			TokenOut:      tokens[out],
		}
		res, err := ps.CalcAmountOut(params)
		require.NoError(t, err)
		ps.UpdateBalance(poolpkg.UpdateBalanceParams{
			TokenAmountIn:  params.TokenAmountIn,
			TokenAmountOut: *res.TokenAmountOut,
			Fee:            *res.Fee,
			SwapInfo:       res.SwapInfo,
		})
	}

	t.Run("token0 in: credit net of fee", func(t *testing.T) {
		ps := newTestSimulator(
			"500000000000000000000000000", "500000000000000000000000000",
			30, 40,
			"10000000000000000000000", "20000000000000",
			false,
		)
		swap(ps, 0, 1, "1000000000000000000")
		// net = floor(1e18 × 10000 / 10030) = 997008973080757726 (< gross 1e18)
		assert.Equal(t, "10000997008973080757726", ps.reserves[0].Dec())
		assert.Equal(t, "19998005982054", ps.reserves[1].Dec())
	})

	t.Run("token1 in: never credited", func(t *testing.T) {
		ps := newTestSimulator(
			"500000000000000000000000000", "500000000000000000000000000",
			30, 40,
			"10000000000000000000000", "20000000000000",
			false,
		)
		swap(ps, 1, 0, "1000000")
		// out = floor(1e6 × 10000 / 10040) × 5e26 / 1e18 = 498007500000000
		assert.Equal(t, "9999999501992500000000", ps.reserves[0].Dec())
		assert.Equal(t, "20000000000000", ps.reserves[1].Dec())
	})

	t.Run("clone isolation", func(t *testing.T) {
		ps := newTestSimulator(
			"500000000000000000000000000", "500000000000000000000000000",
			30, 40,
			"10000000000000000000000", "20000000000000",
			false,
		)
		clone := ps.CloneState().(*PoolSimulator)
		swap(clone, 0, 1, "1000000000000000000")
		assert.Equal(t, "10000000000000000000000", ps.reserves[0].Dec())
		assert.Equal(t, "20000000000000", ps.reserves[1].Dec())
	})
}

// TestPoolSimulator_ConcurrentSafe tests that CalcAmountOut is safe to call
// concurrently (requires -race flag to be meaningful).
func TestPoolSimulator_ConcurrentSafe(t *testing.T) {
	t.Parallel()
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 30,
		"10000000000000000000000", "20000000000000",
		false,
	)
	tokens := ps.GetTokens()
	params := poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{
			Token:  tokens[0],
			Amount: bignumber.NewBig10("1000000000000000000"),
		},
		TokenOut: tokens[1],
	}

	result, err := testutil.MustConcurrentSafe(t, func() (*poolpkg.CalcAmountOutResult, error) {
		return ps.CalcAmountOut(params)
	})
	require.NoError(t, err)
	assert.Equal(t, "1994017946", result.TokenAmountOut.Amount.String())
}

// ── On-chain verification test ───────────────────────────────────────────────
//
// This test fetches live state from a Hyperliquid EVM node and compares the
// simulator output to HyperAMMLens.previewLiquidityQuote.
//
// Required environment variables:
//
//	HYPERAMM_RPC_URL       – Hyperliquid EVM JSON-RPC endpoint
//	HYPERAMM_FACTORY_ADDR  – HyperAMMFactory contract address
//	HYPERAMM_LENS_ADDR     – HyperAMMLens contract address
//	HYPERAMM_MULTICALL     – Multicall3 contract address (ethrpc has no default)
//
// The test is skipped when any required variable is absent or when CI=true.
func TestSimulation_OnChain(t *testing.T) {
	rpcURL := os.Getenv("HYPERAMM_RPC_URL")
	factoryAddr := os.Getenv("HYPERAMM_FACTORY_ADDR")
	lensAddr := os.Getenv("HYPERAMM_LENS_ADDR")
	multicallAddr := os.Getenv("HYPERAMM_MULTICALL")

	if os.Getenv("CI") != "" || rpcURL == "" || factoryAddr == "" || lensAddr == "" || multicallAddr == "" {
		t.Skip("skipping on-chain test: set HYPERAMM_RPC_URL, HYPERAMM_FACTORY_ADDR, HYPERAMM_LENS_ADDR and HYPERAMM_MULTICALL to run")
	}

	ctx := context.Background()

	rpcClient := ethrpc.New(rpcURL).SetMulticallContract(common.HexToAddress(multicallAddr))

	cfg := &Config{
		DexId:   DexType,
		Factory: factoryAddr,
		Lens:    lensAddr,
	}

	updater := NewPoolsListUpdater(cfg, rpcClient)
	pools, _, err := updater.GetNewPools(ctx, nil)
	require.NoError(t, err)
	require.NotEmpty(t, pools, "no pools discovered from factory")

	tracker := NewPoolTracker(cfg, rpcClient)

	simulated := 0
	for _, p := range pools {
		t.Run(p.Address, func(t *testing.T) {
			// GetNewPools leaves decimals at 0 (pool-service fills them after the
			// tracker); read them from the pool contract so the tracker samples the
			// fee grid at the right scale and the simulator actually quotes.
			var dec0, dec1 uint8
			_, err := rpcClient.NewRequest().
				SetContext(ctx).
				AddCall(&ethrpc.Call{
					ABI:    hyperAMMABI,
					Target: p.Address,
					Method: "token0Decimals",
				}, []any{&dec0}).
				AddCall(&ethrpc.Call{
					ABI:    hyperAMMABI,
					Target: p.Address,
					Method: "token1Decimals",
				}, []any{&dec1}).
				Aggregate()
			require.NoError(t, err, "read token decimals")
			p.Tokens[0].Decimals, p.Tokens[1].Decimals = dec0, dec1

			newState, err := tracker.GetNewPoolState(ctx, p, poolpkg.GetNewPoolStateParams{})
			if err != nil {
				// Dead pools (e.g. USDC/UBTC with a stale oracle feed) revert the
				// phase-1 aggregate; they cannot be simulated.
				t.Logf("skip %s: tracker error: %v", p.Address, err)
				return
			}

			p.Extra = newState.Extra
			p.StaticExtra = newState.StaticExtra
			p.Reserves = newState.Reserves
			p.Tokens = newState.Tokens
			p.BlockNumber = newState.BlockNumber

			sim, err := NewPoolSimulator(poolpkg.FactoryParams{EntityPool: p})
			require.NoError(t, err, "a refreshed pool with real decimals must build")

			tokens := sim.GetTokens()

			// Use ~1% of reserve0 as input to keep market impact small.
			reserve0Big, ok := new(big.Int).SetString(newState.Reserves[0], 10)
			if !ok || reserve0Big.Sign() <= 0 {
				t.Logf("skip %s: zero or invalid reserve0", p.Address)
				return
			}
			amountIn := new(big.Int).Div(reserve0Big, big.NewInt(100))
			if amountIn.Sign() <= 0 {
				amountIn.SetInt64(1)
			}

			// Get simulator quote (direction 0→1).
			simResult, err := sim.CalcAmountOut(poolpkg.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{Token: tokens[0], Amount: amountIn},
				TokenOut:      tokens[1],
			})
			require.NoError(t, err, "a refreshed pool must quote a 1%-of-reserve swap")
			simOut := simResult.TokenAmountOut.Amount

			// Get on-chain quote from HyperAMMLens.previewLiquidityQuote.
			type ALMLiquidityQuote struct {
				IsCallbackOnSwap bool
				AmountOut        *big.Int
				AmountInFilled   *big.Int
			}
			var onChainQuote struct{ Quote ALMLiquidityQuote }
			_, err = rpcClient.NewRequest().
				SetContext(ctx).
				AddCall(&ethrpc.Call{
					ABI:    hyperAMMLensABI,
					Target: lensAddr,
					Method: "previewLiquidityQuote",
					Params: []any{
						common.HexToAddress(p.Address),
						true, // isZeroToOne
						amountIn,
						big.NewInt(0), // amountOutMin
					},
				}, []any{&onChainQuote}).
				Call()
			require.NoError(t, err, "lens previewLiquidityQuote")
			onChainOut := onChainQuote.Quote.AmountOut
			require.NotNil(t, onChainOut)
			require.Positive(t, onChainOut.Sign(), "lens quote must be positive")

			t.Logf("pool %s: amountIn=%s simOut=%s onChainOut=%s",
				p.Address, amountIn, simOut, onChainOut)

			// The tracked snapshot and the lens quote can be a block apart (the
			// oracle price and fee curve move with HyperCore state). Accept ≤2% deviation.
			diff := new(big.Int).Sub(simOut, onChainOut)
			diff.Abs(diff)
			threshold := new(big.Int).Div(new(big.Int).Mul(onChainOut, big.NewInt(2)), big.NewInt(100))
			assert.True(t, diff.Cmp(threshold) <= 0,
				"simulator output %s deviates >2%% from on-chain quote %s (diff=%s)",
				simOut, onChainOut, diff)
			simulated++
		})
	}
	// Dead pools may legitimately skip at the tracker, but if EVERY pool skipped
	// (broken RPC, wrong lens/multicall) the test compared nothing and must fail.
	require.Positive(t, simulated, "no pool was simulated")
}

// newRealPoolSimulator builds a simulator from the real USDC/WHYPE pool snapshot
// captured atomically at HyperEVM block 53410685 (state + fee grid + router quotes
// in one Multicall3 aggregate3). The fixture timestamp is historical, so it is
// loaded in indexing mode (StaleCheck=false).
func newRealPoolSimulator(t *testing.T) *PoolSimulator {
	t.Helper()
	b, err := os.ReadFile("testdata/pool.json")
	require.NoError(t, err)
	var ep entity.Pool
	require.NoError(t, json.Unmarshal(b, &ep))
	sim, err := NewPoolSimulator(poolpkg.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	return sim
}

// TestPoolSimulator_CalcAmountOut_RealFixture pins quotes against the real pool.
// Expected outputs at 1/10/29 USDC and 0.01/0.76/0.78 WHYPE are wei-exact matches
// of HyperAMMSwapRouter.previewLiquidityQuote at the same block. 0.1/0.2/0.5 WHYPE
// sit between fee samples: the upward-rounded chord (odd values rounded up to the
// chain's 2-bps steps) under-quotes by 1181 wei at 0.1 and 17102 wei at 0.5
// (conservative) where the old amount-0 fee over-quoted ~176 bps.
// Amounts past the available liquidity must error, mirroring the on-chain
// InsufficientHedgeCapacity (30 USDC) and InsufficientLiquidity (0.8+ WHYPE) reverts.
func TestPoolSimulator_CalcAmountOut_RealFixture(t *testing.T) {
	t.Parallel()
	ps := newRealPoolSimulator(t)

	testutil.TestCalcAmountOut(t, ps, map[int]map[int]map[string]string{
		0: {1: {
			"1000000":     "16890986845274127",  // 1 USDC, chain-exact (fee 6)
			"10000000":    "168876167604462834", // 10 USDC, chain-exact (fee 8)
			"15000000":    "253314251406694251", // 15 USDC, flat 8-bps plateau
			"29000000":    "488277241649104438", // 29 USDC, chain-exact (interpolated fee 38)
			"30000000":    ErrInsufficientReserve.Error(),
			"10000000000": ErrInsufficientReserve.Error(),
		}},
		1: {0: {
			"10000000000000000":     "591117",   // 0.01 WHYPE, chain-exact (fee 8)
			"100000000000000000":    "5908809",  // 0.1 WHYPE, chain 5909990 (−1181 wei, even-rounded fee 12 vs 10)
			"200000000000000000":    "11808183", // 0.2 WHYPE, even-rounded fee 20 vs plain chord 19
			"500000000000000000":    "29027968", // 0.5 WHYPE, chain 29045070 (−17102 wei, even-rounded fee 190 vs 184)
			"760000000000000000":    "44053341", // 0.76 WHYPE, chain-exact (fee cap 206)
			"780000000000000000":    "45212639", // 0.78 WHYPE, chain-exact
			"800000000000000000":    ErrInsufficientReserve.Error(),
			"100000000000000000000": ErrInsufficientReserve.Error(),
		}},
	})
}

// executorCapture is one pristine router.swap(DirectSwapParams) execution captured
// via eth_call + state overrides at a pinned HyperEVM block: pool state, the fee
// curve sampled in the same block, and the recipient balance delta (= swap output).
type executorCapture struct {
	Block     uint64      `json:"block"`
	R0        string      `json:"r0"`
	R1        string      `json:"r1"`
	Fp01      string      `json:"fp01"`
	Fp10      string      `json:"fp10"`
	Fees      [2][][2]any `json:"fees"`
	Dir       int         `json:"dir"`
	Amt       string      `json:"amt"`
	Out       string      `json:"out"`
	RevertAmt string      `json:"revertAmt,omitempty"`
}

func (c executorCapture) simulator(t *testing.T) *PoolSimulator {
	t.Helper()
	samples := [2][]FeeSample{}
	for d := 0; d < 2; d++ {
		for _, pt := range c.Fees[d] {
			amtStr, _ := pt[0].(string)
			fee, _ := pt[1].(float64)
			samples[d] = append(samples[d], FeeSample{
				Amount: uint256.MustFromDecimal(amtStr),
				FeeBps: uint64(fee),
			})
		}
	}
	extraB, err := json.Marshal(Extra{
		FairPriceFrom: [2]*uint256.Int{uint256.MustFromDecimal(c.Fp01), uint256.MustFromDecimal(c.Fp10)},
		RefFeeFrom:    [2]uint64{samples[0][0].FeeBps, samples[1][0].FeeBps},
		FeeSamples:    samples,
	})
	require.NoError(t, err)
	staticExtraB, err := json.Marshal(StaticExtra{SwapFeeModule: "0x8c2b31ce1f1ae032dd7a8ef883d262bba9a00eae"})
	require.NoError(t, err)
	ep := entity.Pool{
		Address:     "0x52c3b1078e5709c9e20f09962d304b33c9c1afe7",
		Exchange:    DexType,
		Type:        DexType,
		Reserves:    []string{c.R0, c.R1},
		Tokens:      []*entity.PoolToken{{Address: "0xb88339cb7199b77e23db6e890353e22632ba630f", Decimals: 6, Swappable: true}, {Address: "0x5555555555555555555555555555555555555555", Decimals: 18, Swappable: true}},
		Extra:       string(extraB),
		StaticExtra: string(staticExtraB),
		BlockNumber: c.Block,
	}
	sim, err := NewPoolSimulator(poolpkg.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	return sim
}

// TestPoolSimulator_CapEnteringSegment pins a quote inside the segment where the
// curve enters its cap (200 → 206, next sample 206). The curve is concave there,
// so the chord under-fees and over-quotes. Captured at block 53427407 on the
// keyless official RPC: fee grid, the true fee at the swap amount (206) and a
// pristine router.swap balance delta, all in one atomic multicall (same block).
// The plateau rule charges the upper fee, which IS the true fee here, so the
// quote is wei-exact; the old chord over-quoted.
func TestPoolSimulator_CapEnteringSegment(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/cap_segment.json")
	require.NoError(t, err)
	var c executorCapture
	require.NoError(t, json.Unmarshal(b, &c))
	ps := c.simulator(t)

	amt := uint256.MustFromDecimal(c.Amt)
	samples := ps.FeeSamples[c.Dir]
	var lo, hi *FeeSample
	for j := 0; j+1 < len(samples); j++ {
		if samples[j].Amount.Lt(amt) && amt.Lt(samples[j+1].Amount) {
			lo, hi = &samples[j], &samples[j+1]
			require.Less(t, j+2, len(samples), "upper point must have a next sample")
			assert.Equal(t, hi.FeeBps, samples[j+2].FeeBps, "upper point must be on the plateau")
			break
		}
	}
	require.NotNil(t, lo, "amount must sit strictly inside a segment")
	require.Greater(t, hi.FeeBps, lo.FeeBps, "segment must be rising into the cap")

	fee, err := ps.feeFor(c.Dir, amt)
	require.NoError(t, err)
	assert.Equal(t, hi.FeeBps, fee, "cap-entering segment must charge the upper fee")

	res, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: ps.GetTokens()[c.Dir], Amount: amt.ToBig()},
		TokenOut:      ps.GetTokens()[1-c.Dir],
	})
	require.NoError(t, err)
	chainOut, ok := new(big.Int).SetString(c.Out, 10)
	require.True(t, ok)
	assert.LessOrEqual(t, res.TokenAmountOut.Amount.Cmp(chainOut), 0, "quote must not over-quote router.swap")
	assert.Equal(t, c.Out, res.TokenAmountOut.Amount.String(), "plateau fee is the true fee: wei-exact")
}

// TestPoolSimulator_SameDirectionReuse pins two same-direction router.swap runs
// from the same holder in ONE multicall at block 53434223 (testdata/reuse.json):
// a = maxIn/2 then b = maxIn/4, both grid knots.
// The second swap pays fee(a+b) = 206 on the pristine curve, NOT fee(b) = 14:
// the chain charges the cumulative gross input per direction within the block.
// UpdateBalance must therefore carry the consumed input into the next fee lookup.
func TestPoolSimulator_SameDirectionReuse(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/reuse.json")
	require.NoError(t, err)
	var c executorCapture
	require.NoError(t, json.Unmarshal(b, &c))
	var x struct {
		Amt2  string `json:"amt2"`
		Out2  string `json:"out2"`
		FeeAB uint64 `json:"feeAB"`
	}
	require.NoError(t, json.Unmarshal(b, &x))
	ps := c.simulator(t)
	tokenIn, tokenOut := ps.GetTokens()[c.Dir], ps.GetTokens()[1-c.Dir]

	swap := func(ps *PoolSimulator, in, out int, amt *big.Int) *poolpkg.CalcAmountOutResult {
		t.Helper()
		res, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
			TokenAmountIn: poolpkg.TokenAmount{Token: ps.GetTokens()[in], Amount: amt},
			TokenOut:      ps.GetTokens()[out],
		})
		require.NoError(t, err)
		ps.UpdateBalance(poolpkg.UpdateBalanceParams{
			TokenAmountIn:  poolpkg.TokenAmount{Token: ps.GetTokens()[in], Amount: amt},
			TokenAmountOut: *res.TokenAmountOut,
			Fee:            *res.Fee,
			SwapInfo:       res.SwapInfo,
		})
		return res
	}

	amtA, ok := new(big.Int).SetString(c.Amt, 10)
	require.True(t, ok)
	amtB, ok := new(big.Int).SetString(x.Amt2, 10)
	require.True(t, ok)
	chainOut2, ok := new(big.Int).SetString(x.Out2, 10)
	require.True(t, ok)

	// Pristine first swap is wei-exact at the fee(a) knot.
	pristineFeeB, err := ps.feeFor(c.Dir, uint256.MustFromDecimal(x.Amt2))
	require.NoError(t, err)
	clone := ps.CloneState().(*PoolSimulator)
	res1 := swap(ps, c.Dir, 1-c.Dir, amtA)
	assert.Equal(t, c.Out, res1.TokenAmountOut.Amount.String())

	// An opposite-direction swap in between must NOT reset the consumed input.
	swap(ps, 1-c.Dir, c.Dir, ps.FeeSamples[1-c.Dir][1].Amount.ToBig())

	// Second same-direction swap pays fee(consumed+amount) = fee(a+b), wei-exact.
	fee, err := ps.feeFor(c.Dir, uint256.MustFromDecimal(x.Amt2))
	require.NoError(t, err)
	assert.Equal(t, x.FeeAB, fee, "fee lookup must use consumed+amount")
	res2, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: amtB},
		TokenOut:      tokenOut,
	})
	require.NoError(t, err)
	assert.LessOrEqual(t, res2.TokenAmountOut.Amount.Cmp(chainOut2), 0, "must not over-quote router.swap")
	assert.Equal(t, x.Out2, res2.TokenAmountOut.Amount.String(), "second swap pays fee(a+b): wei-exact")

	// The clone taken before the swaps must not see the consumed input.
	feeClone, err := clone.feeFor(c.Dir, uint256.MustFromDecimal(x.Amt2))
	require.NoError(t, err)
	assert.Equal(t, pristineFeeB, feeClone, "CloneState must not share consumed state")
}

// TestPoolSimulator_ExecutorPath pins quotes against the call the executor really
// makes: HyperAMMSwapRouter.swap(DirectSwapParams), measured as the recipient's
// balance delta, one pristine swap per pinned block (single_runs at blocks
// 53421321..53421333; on-chain binary-search fill boundaries at 53422720/53422727
// where amt succeeds and amt+1 reverts InsufficientLiquidity).
func TestPoolSimulator_ExecutorPath(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/executor.json")
	require.NoError(t, err)
	var caps []executorCapture
	require.NoError(t, json.Unmarshal(b, &caps))
	require.Len(t, caps, 8)

	for _, c := range caps {
		ps := c.simulator(t)
		tokenIn, tokenOut := ps.GetTokens()[c.Dir], ps.GetTokens()[1-c.Dir]
		amt := new(big.Int)
		_, ok := amt.SetString(c.Amt, 10)
		require.True(t, ok)

		res, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
			TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: amt},
			TokenOut:      tokenOut,
		})
		require.NoError(t, err, "block %d dir %d amt %s", c.Block, c.Dir, c.Amt)
		assert.Equal(t, c.Out, res.TokenAmountOut.Amount.String(),
			"block %d dir %d amt %s: executor balance delta", c.Block, c.Dir, c.Amt)

		si, ok := res.SwapInfo.(SwapInfo)
		require.True(t, ok)
		amtIn := uint256.MustFromDecimal(c.Amt)
		fee, err := ps.feeFor(c.Dir, amtIn)
		require.NoError(t, err)
		wantNet := big256.MulDivDown(new(uint256.Int), amtIn, big256.UBasisPoint,
			new(uint256.Int).Add(big256.UBasisPoint, uint256.NewInt(fee)))
		assert.True(t, si.AmountInAfterFee.Eq(wantNet), "SwapInfo net input")

		if c.RevertAmt != "" {
			hi := new(big.Int)
			_, ok := hi.SetString(c.RevertAmt, 10)
			require.True(t, ok)
			_, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: hi},
				TokenOut:      tokenOut,
			})
			assert.ErrorIs(t, err, ErrInsufficientReserve,
				"block %d dir %d amt+1 %s must not fill", c.Block, c.Dir, c.RevertAmt)
		}
	}
}

func BenchmarkPoolSimulator_CalcAmountOut(b *testing.B) {
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 30,
		"10000000000000000000000", "20000000000000",
		false,
	)
	tokens := ps.GetTokens()
	params := poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tokens[0], Amount: bignumber.NewBig10("1000000000000000000")},
		TokenOut:      tokens[1],
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ps.CalcAmountOut(params); err != nil {
			b.Fatal(err)
		}
	}
}

// A quote result must cost one backing allocation plus the SwapInfo interface box.
// AllocsPerRun forbids t.Parallel.
func TestPoolSimulator_CalcAmountOut_Allocs(t *testing.T) {
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 30,
		"10000000000000000000000", "20000000000000",
		false,
	)
	tokens := ps.GetTokens()
	params := poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tokens[0], Amount: bignumber.NewBig10("1000000000000000000")},
		TokenOut:      tokens[1],
	}
	allocs := testing.AllocsPerRun(100, func() {
		if _, err := ps.CalcAmountOut(params); err != nil {
			t.Fatal(err)
		}
	})
	assert.LessOrEqual(t, allocs, float64(2), "CalcAmountOut must use one backing struct")
}

// consumed accumulates the gross input of every same-direction swap (fee(consumed + amount)
// on chain), not only the last one.
func TestPoolSimulator_ConsumedAccumulates(t *testing.T) {
	t.Parallel()
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 40,
		"10000000000000000000000", "20000000000000",
		false,
	)
	tokens := ps.GetTokens()
	for _, amt := range []int64{100, 200, 300} {
		ps.UpdateBalance(poolpkg.UpdateBalanceParams{
			TokenAmountIn:  poolpkg.TokenAmount{Token: tokens[0], Amount: big.NewInt(amt)},
			TokenAmountOut: poolpkg.TokenAmount{Token: tokens[1], Amount: big.NewInt(1)},
		})
	}
	assert.Equal(t, uint64(600), ps.consumed[0].Uint64())
	assert.Nil(t, ps.consumed[1])
}
