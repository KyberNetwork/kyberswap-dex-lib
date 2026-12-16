package euclideanhub

import (
	"errors"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	testHubAddr = "0x932cb118f8243ee8143af328a50b5b9f98db80c9"
	testUSDC    = "0xb88339cb7199b77e23db6e890353e22632ba630f"
	testWHYPE   = "0x5555555555555555555555555555555555555555"
	testUBTC    = "0x9fdbda0a5e284c32744d2f17ee5c74b284993463"
)

func makeTestEntityPool(t *testing.T, extra Extra) entity.Pool {
	t.Helper()
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		t.Fatalf("marshal extra: %v", err)
	}
	tokens := make([]*entity.PoolToken, 0, len(extra.Assets))
	reserves := make(entity.PoolReserves, 0, len(extra.Assets))
	for _, a := range extra.Assets {
		tokens = append(tokens, &entity.PoolToken{
			Address:   strings.ToLower(a.Token),
			Decimals:  a.Decimals,
			Swappable: a.Active,
		})
		reserves = append(reserves, new(uint256.Int).Add(a.HotReserve, a.LastVaultAssets).Dec())
	}
	return entity.Pool{
		Address:     testHubAddr,
		Exchange:    DexType,
		Type:        DexType,
		BlockNumber: extra.BlockNumber,
		Tokens:      tokens,
		Reserves:    reserves,
		Extra:       string(extraBytes),
	}
}

func makeFixtureExtra() Extra {
	return Extra{
		BlockNumber:         53_145_003,
		BlockTimestamp:      1_765_000_000,
		QuoteToken:          testUSDC,
		SwapsPaused:         false,
		RebalFloorBps:       1,
		MaxHalfSpreadBps:    80,
		ProtocolFeeShareBps: 1_500,
		Assets: []*AssetState{
			{
				Token:             testUSDC,
				IsQuote:           true,
				Active:            true,
				Decimals:          6,
				HotReserve:        uint256.MustFromDecimal("1000000000000"),
				LastVaultAssets:   uint256.MustFromDecimal("4000000000000"),
				LastSpotMidWad:    uint256.MustFromDecimal("1000000000000000000"),
				LastUpdateTs:      1_765_000_000,
				LastSwapBlock:     53_145_000,
				TargetWeightBps:   5_000,
				BaseHalfSpreadBps: 1,
				SpotMidWad:        uint256.MustFromDecimal("1000000000000000000"),
				OracleHealthy:     true,
			},
			{
				Token:              testWHYPE,
				IsQuote:            false,
				Active:             true,
				Decimals:           18,
				HotReserve:         uint256.MustFromDecimal("6666600000000000000000"),
				LastVaultAssets:    uint256.MustFromDecimal("26666400000000000000000"),
				LastSpotMidWad:     uint256.MustFromDecimal("60000000000000000000"),
				LastUpdateTs:       1_765_000_000,
				LastSwapBlock:      53_145_000,
				TargetWeightBps:    2_000,
				BaseHalfSpreadBps:  4,
				SkewBps:            20,
				SizeImpactBps:      12,
				MaxOracleSpreadBps: 200,
				SpotMidWad:         uint256.MustFromDecimal("60000000000000000000"),
				L1SpreadBps:        1,
				PerpMidWad:         uint256.MustFromDecimal("60000000000000000000"),
				OracleHealthy:      true,
			},
			{
				Token:              testUBTC,
				IsQuote:            false,
				Active:             true,
				Decimals:           8,
				HotReserve:         uint256.MustFromDecimal("3409090909"),
				LastVaultAssets:    uint256.NewInt(0),
				LastSpotMidWad:     uint256.MustFromDecimal("44000000000000000000000"),
				LastUpdateTs:       1_765_000_000,
				LastSwapBlock:      53_145_000,
				TargetWeightBps:    1_500,
				BaseHalfSpreadBps:  3,
				SkewBps:            20,
				SizeImpactBps:      12,
				MaxOracleSpreadBps: 200,
				SpotMidWad:         uint256.MustFromDecimal("44000000000000000000000"),
				L1SpreadBps:        0,
				PerpMidWad:         uint256.MustFromDecimal("44000000000000000000000"),
				OracleHealthy:      true,
			},
		},
	}
}

func mustBig(dec string) *big.Int {
	v, ok := new(big.Int).SetString(dec, 10)
	if !ok {
		panic("bad big.Int: " + dec)
	}
	return v
}

func TestExactWeiParityWithSoliditySequence(t *testing.T) {
	sim, err := NewPoolSimulatorFromEntity(makeTestEntityPool(t, makeFixtureExtra()))
	if err != nil {
		t.Fatalf("NewPoolSimulatorFromEntity: %v", err)
	}

	// Swap 1 (block 53_145_003): 5,000 USDC -> WHYPE
	in1 := mustBig("5000000000")
	r1, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testUSDC, Amount: in1},
		TokenOut:      testWHYPE,
	})
	if err != nil {
		t.Fatalf("swap 1: %v", err)
	}
	if r1.TokenAmountOut.Amount.String() != "83287416666666666666" || r1.SwapInfo.(*SwapInfo).SpreadPpm != 551 {
		t.Fatalf("swap 1 mismatch: out=%s spread=%d", r1.TokenAmountOut.Amount, r1.SwapInfo.(*SwapInfo).SpreadPpm)
	}
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testUSDC, Amount: in1},
		TokenAmountOut: *r1.TokenAmountOut,
		Fee:            *r1.Fee,
		SwapInfo:       r1.SwapInfo,
	})

	// Swap 2 (same block): 50 WHYPE -> UBTC (direct cross-asset)
	in2 := mustBig("50000000000000000000")
	r2, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testWHYPE, Amount: in2},
		TokenOut:      testUBTC,
	})
	if err != nil {
		t.Fatalf("swap 2: %v", err)
	}
	if r2.TokenAmountOut.Amount.String() != "6813012" || r2.SwapInfo.(*SwapInfo).SpreadPpm != 758 {
		t.Fatalf("swap 2 mismatch: out=%s spread=%d", r2.TokenAmountOut.Amount, r2.SwapInfo.(*SwapInfo).SpreadPpm)
	}
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testWHYPE, Amount: in2},
		TokenAmountOut: *r2.TokenAmountOut,
		Fee:            *r2.Fee,
		SwapInfo:       r2.SwapInfo,
	})

	// Next block: same-block flow resets, skew persists
	sim.BlockNumber++

	r3, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testUSDC, Amount: in1},
		TokenOut:      testWHYPE,
	})
	if err != nil {
		t.Fatalf("swap 3: %v", err)
	}
	if r3.TokenAmountOut.Amount.String() != "83287249999999999999" || r3.SwapInfo.(*SwapInfo).SpreadPpm != 553 {
		t.Fatalf("swap 3 mismatch: out=%s spread=%d", r3.TokenAmountOut.Amount, r3.SwapInfo.(*SwapInfo).SpreadPpm)
	}
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testUSDC, Amount: in1},
		TokenAmountOut: *r3.TokenAmountOut,
		Fee:            *r3.Fee,
		SwapInfo:       r3.SwapInfo,
	})

	in4 := mustBig("166000000000000000000")
	r4, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testWHYPE, Amount: in4},
		TokenOut:      testUBTC,
	})
	if err != nil {
		t.Fatalf("swap 4: %v", err)
	}
	if r4.TokenAmountOut.Amount.String() != "22608158" || r4.SwapInfo.(*SwapInfo).SpreadPpm != 1246 {
		t.Fatalf("swap 4 mismatch: out=%s spread=%d", r4.TokenAmountOut.Amount, r4.SwapInfo.(*SwapInfo).SpreadPpm)
	}
}

func TestCrossAssetSplitInvarianceAndCloneState(t *testing.T) {
	base, err := NewPoolSimulatorFromEntity(makeTestEntityPool(t, makeFixtureExtra()))
	if err != nil {
		t.Fatalf("NewPoolSimulatorFromEntity: %v", err)
	}
	totalIn := mustBig("2500000000000000000000")
	single, err := base.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testWHYPE, Amount: totalIn},
		TokenOut:      testUBTC,
	})
	if err != nil {
		t.Fatalf("single CalcAmountOut: %v", err)
	}

	cloned := base.CloneState().(*PoolSimulator)
	chunk := new(big.Int).Div(totalIn, big.NewInt(10))
	splitSum := new(big.Int)
	for i := 0; i < 10; i++ {
		r, err := cloned.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: testWHYPE, Amount: chunk},
			TokenOut:      testUBTC,
		})
		if err != nil {
			t.Fatalf("split leg %d: %v", i, err)
		}
		splitSum.Add(splitSum, r.TokenAmountOut.Amount)
		cloned.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: testWHYPE, Amount: chunk},
			TokenAmountOut: *r.TokenAmountOut,
			Fee:            *r.Fee,
			SwapInfo:       r.SwapInfo,
		})
	}

	if splitSum.Cmp(single.TokenAmountOut.Amount) > 0 {
		t.Fatalf("split invariance violated: 10x=%s > 1x=%s", splitSum, single.TokenAmountOut.Amount)
	}
	if base.Assets[testWHYPE].BlockInFlowPpm != 0 {
		t.Fatalf("CloneState leaked mutation into base simulator")
	}
	if cloned.Assets[testWHYPE].BlockInFlowPpm == 0 {
		t.Fatalf("UpdateBalance did not update cloned same-block flow")
	}
}

func TestGuardrailsAndJitVaultGas(t *testing.T) {
	paused := makeFixtureExtra()
	paused.SwapsPaused = true
	simPaused, _ := NewPoolSimulatorFromEntity(makeTestEntityPool(t, paused))
	if _, err := simPaused.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testUSDC, Amount: big.NewInt(1_000_000)},
		TokenOut:      testWHYPE,
	}); !errors.Is(err, ErrSwapsPaused) {
		t.Fatalf("expected ErrSwapsPaused, got %v", err)
	}

	sim, _ := NewPoolSimulatorFromEntity(makeTestEntityPool(t, makeFixtureExtra()))
	whale, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testUSDC, Amount: mustBig("450000000000")},
		TokenOut:      testWHYPE,
	})
	if err != nil {
		t.Fatalf("whale CalcAmountOut: %v", err)
	}
	if whale.Gas != defaultGasOneHop+defaultGasJitVault {
		t.Fatalf("expected JIT gas %d, got %d", defaultGasOneHop+defaultGasJitVault, whale.Gas)
	}
}

// TestLiveMainnetZeroWeiParity verifies 0-wei / 0-ppm parity against a real pinned HyperEVM Mainnet
// (Chain ID 999, Block 53,151,707) EuclideanLens.getFullHubSnapshot(0x932c...0C9) + on-chain quoteExactInput.
func TestLiveMainnetZeroWeiParity(t *testing.T) {
	raw, err := os.ReadFile("testdata/mainnet_parity.json")
	if err != nil {
		t.Fatalf("read testdata/mainnet_parity.json: %v", err)
	}
	var vec struct {
		BlockNumber         uint64 `json:"blockNumber"`
		BlockTimestamp      uint64 `json:"blockTimestamp"`
		QuoteToken          string `json:"quoteToken"`
		SwapsPaused         bool   `json:"swapsPaused"`
		RebalFloorBps       uint16 `json:"rebalFloorBps"`
		MaxHalfSpreadBps    uint16 `json:"maxHalfSpreadBps"`
		ProtocolFeeShareBps uint16 `json:"protocolFeeShareBps"`
		Assets              []struct {
			Token              string `json:"token"`
			IsQuote            bool   `json:"isQuote"`
			Active             bool   `json:"active"`
			Decimals           uint8  `json:"decimals"`
			HotReserve         string `json:"hotReserve"`
			LastVaultAssets    string `json:"lastVaultAssets"`
			LastSpotMidWad     string `json:"lastSpotMidWad"`
			LastUpdateTs       uint64 `json:"lastUpdateTs"`
			EwmaJumpPpm        uint32 `json:"ewmaJumpPpm"`
			EwmaBasisPpm       int32  `json:"ewmaBasisPpm"`
			LastSwapBlock      uint64 `json:"lastSwapBlock"`
			BlockInFlowPpm     uint32 `json:"blockInFlowPpm"`
			BlockOutFlowPpm    uint32 `json:"blockOutFlowPpm"`
			TargetWeightBps    uint16 `json:"targetWeightBps"`
			BaseHalfSpreadBps  uint16 `json:"baseHalfSpreadBps"`
			SkewBps            uint16 `json:"skewBps"`
			SizeImpactBps      uint16 `json:"sizeImpactBps"`
			MaxOracleSpreadBps uint16 `json:"maxOracleSpreadBps"`
			SpotMidWad         string `json:"spotMidWad"`
			L1SpreadBps        uint64 `json:"l1SpreadBps"`
			PerpMidWad         string `json:"perpMidWad"`
			OracleHealthy      bool   `json:"oracleHealthy"`
		} `json:"assets"`
		TokenIn           string `json:"tokenIn"`
		TokenOut          string `json:"tokenOut"`
		AmountIn          string `json:"amountIn"`
		ExpectedAmountOut string `json:"expectedAmountOut"`
		ExpectedSpreadPpm uint64 `json:"expectedSpreadPpm"`
	}
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("unmarshal mainnet_parity.json: %v", err)
	}

	assets := make([]*AssetState, 0, len(vec.Assets))
	for _, a := range vec.Assets {
		assets = append(assets, &AssetState{
			Token:              a.Token,
			IsQuote:            a.IsQuote,
			Active:             a.Active,
			Decimals:           a.Decimals,
			HotReserve:         uint256.MustFromDecimal(a.HotReserve),
			LastVaultAssets:    uint256.MustFromDecimal(a.LastVaultAssets),
			LastSpotMidWad:     uint256.MustFromDecimal(a.LastSpotMidWad),
			LastUpdateTs:       a.LastUpdateTs,
			EwmaJumpPpm:        a.EwmaJumpPpm,
			EwmaBasisPpm:       a.EwmaBasisPpm,
			LastSwapBlock:      a.LastSwapBlock,
			BlockInFlowPpm:     a.BlockInFlowPpm,
			BlockOutFlowPpm:    a.BlockOutFlowPpm,
			TargetWeightBps:    a.TargetWeightBps,
			BaseHalfSpreadBps:  a.BaseHalfSpreadBps,
			SkewBps:            a.SkewBps,
			SizeImpactBps:      a.SizeImpactBps,
			MaxOracleSpreadBps: a.MaxOracleSpreadBps,
			SpotMidWad:         uint256.MustFromDecimal(a.SpotMidWad),
			L1SpreadBps:        a.L1SpreadBps,
			PerpMidWad:         uint256.MustFromDecimal(a.PerpMidWad),
			OracleHealthy:      a.OracleHealthy,
		})
	}

	extra := Extra{
		BlockNumber:         vec.BlockNumber,
		BlockTimestamp:      vec.BlockTimestamp,
		QuoteToken:          vec.QuoteToken,
		SwapsPaused:         vec.SwapsPaused,
		RebalFloorBps:       vec.RebalFloorBps,
		MaxHalfSpreadBps:    vec.MaxHalfSpreadBps,
		ProtocolFeeShareBps: vec.ProtocolFeeShareBps,
		Assets:              assets,
	}
	sim, err := NewPoolSimulatorFromEntity(makeTestEntityPool(t, extra))
	if err != nil {
		t.Fatalf("NewPoolSimulatorFromEntity(mainnet): %v", err)
	}
	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: vec.TokenIn, Amount: mustBig(vec.AmountIn)},
		TokenOut:      vec.TokenOut,
	})
	if err != nil {
		t.Fatalf("CalcAmountOut(mainnet): %v", err)
	}
	if res.TokenAmountOut.Amount.String() != vec.ExpectedAmountOut ||
		res.SwapInfo.(*SwapInfo).SpreadPpm != vec.ExpectedSpreadPpm {
		t.Fatalf("LIVE MAINNET DRIFT at block %d: got out=%s spread=%d, want out=%s spread=%d",
			vec.BlockNumber, res.TokenAmountOut.Amount, res.SwapInfo.(*SwapInfo).SpreadPpm,
			vec.ExpectedAmountOut, vec.ExpectedSpreadPpm)
	}
}
