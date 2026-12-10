package dexT1

import (
	"math/big"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// newArbWstEthWethSim builds a simulator from the real arbitrum pool
// 0x0b1a513ee24972daef112bc777a5610d4325c9e7 (wstETH/WETH) state captured at block 531633749.
// token0 = wstETH, token1 = WETH. See _work/capture/pool_B.json and chain_B.json.
func newArbWstEthWethSim(t *testing.T) *PoolSimulator {
	t.Helper()
	flat := func(v string) TokenLimit {
		return TokenLimit{Available: bignumber.NewBig(v), ExpandsTo: bignumber.NewBig(v), ExpandDuration: big.NewInt(0)}
	}
	return &PoolSimulator{
		Info: poolpkg.PoolInfo{
			Address:     "0x0b1a513ee24972daef112bc777a5610d4325c9e7",
			Exchange:    DexType,
			Type:        DexType,
			Tokens:      []string{"0x5979d7b546e38e414f7e9822514be443a4800529", "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"},
			Reserves:    []*big.Int{bignumber.NewBig("524903660343485000000"), bignumber.NewBig("217561206816736000000")},
			BlockNumber: 531633749,
			SwapFee:     big.NewInt(500),
		},
		CollateralReserves: CollateralReserves{
			Token0RealReserves:      bignumber.NewBig("273107574969880"),
			Token1RealReserves:      bignumber.NewBig("113200401344918"),
			Token0ImaginaryReserves: bignumber.NewBig("363271411124563591"),
			Token1ImaginaryReserves: bignumber.NewBig("453914354183220170"),
		},
		DebtReserves: DebtReserves{
			Token0Debt:              bignumber.NewBig("83541650732259"),
			Token1Debt:              bignumber.NewBig("314860579486124"),
			Token0RealReserves:      bignumber.NewBig("251796085373605"),
			Token1RealReserves:      bignumber.NewBig("104360805471818"),
			Token0ImaginaryReserves: bignumber.NewBig("334919191556659999"),
			Token1ImaginaryReserves: bignumber.NewBig("418487721589682220"),
		},
		DexLimits: DexLimits{
			WithdrawableToken0: flat("273107574969880177349"),
			WithdrawableToken1: flat("113200401344918060011"),
			BorrowableToken0:   flat("419409565847217172145"),
			BorrowableToken1:   flat("319222747670085964708"),
		},
		CenterPrice:    bignumber.NewBig("1251398161379955310000000000"),
		Token0Decimals: 18,
		Token1Decimals: 18,
		SyncTimestamp:  time.Now().Unix(),
		StaticExtra:    StaticExtra{HasNative: true},
	}
}

// quoteAndApply runs CalcAmountOut then UpdateBalance, mirroring one use of the pool in a route.
func quoteAndApply(s *PoolSimulator, tokenIn string, amountIn *big.Int) (*big.Int, error) {
	res, err := s.CalcAmountOut(poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenOut:      lo.Ternary(tokenIn == s.Info.Tokens[0], s.Info.Tokens[1], s.Info.Tokens[0]),
	})
	if err != nil {
		return nil, err
	}
	s.UpdateBalance(poolpkg.UpdateBalanceParams{
		TokenAmountIn:  poolpkg.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	return res.TokenAmountOut.Amount, nil
}

// requireClose asserts out matches the chain amount within a few 1e12-adjusted units (the grid
// granularity of fromAdjustedAmount for 18-decimal tokens is 1e6 wei).
func requireClose(t *testing.T, want, got *big.Int) {
	t.Helper()
	diff := new(big.Int).Abs(new(big.Int).Sub(want, got))
	require.LessOrEqual(t, diff.Cmp(big.NewInt(1e7)), 0, "want %s got %s diff %s", want, got, diff)
}

// TestPaybackExceedsDebt_Single pins single swaps that revert on chain with Panic(0x11) because the
// debt-pool payback of the input token exceeds the pool's borrow balance of that token.
// Chain results captured at block 531633748 (_work/capture/chain_B.json).
func TestPaybackExceedsDebt_Single(t *testing.T) {
	t.Parallel()
	wstETH, weth := "0x5979d7b546e38e414f7e9822514be443a4800529", "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"
	cases := []struct {
		name      string
		tokenIn   string
		amountIn  string
		expectOut string // empty => chain reverted, dex-lib must error
	}{
		{"600 WETH ok", weth, "600000000000000000000", "479615180687635000000"},
		{"656.59 WETH payback underflow", weth, "656590000000000000000", ""},
		{"1000 WETH payback underflow", weth, "1000000000000000000000", ""},
		{"170 wstETH ok", wstETH, "170000000000000000000", "212260279543228000000"},
		{"180 wstETH payback underflow", wstETH, "180000000000000000000", ""},
		{"250 wstETH payback underflow", wstETH, "250000000000000000000", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newArbWstEthWethSim(t)
			out, err := quoteAndApply(s, tc.tokenIn, bignumber.NewBig(tc.amountIn))
			if tc.expectOut == "" {
				require.ErrorIs(t, err, ErrPaybackExceedsDebt, "chain reverted with Panic(0x11); dex-lib must error")
				return
			}
			require.NoError(t, err)
			requireClose(t, bignumber.NewBig(tc.expectOut), out)
		})
	}
}

// TestPaybackExceedsDebt_Sequence pins a 6-swap route where the 6th use reverts on chain with
// Panic(0x11): after five paybacks the WETH debt is nearly exhausted, so the sixth payback underflows.
// Intermediate outputs drift by a few adjusted units from the pre-existing debt-reserve update
// approximation, so only the first output is anchored; the assertion that matters is the 6th error.
func TestPaybackExceedsDebt_Sequence(t *testing.T) {
	t.Parallel()
	weth := "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"
	s := newArbWstEthWethSim(t)
	for i := 0; i < 6; i++ {
		out, err := quoteAndApply(s, weth, bignumber.NewBig("110000000000000000000"))
		if i == 5 {
			require.ErrorIs(t, err, ErrPaybackExceedsDebt, "6th swap: chain reverted with Panic(0x11); dex-lib must error")
			return
		}
		require.NoError(t, err, "step %d", i+1)
		if i == 0 {
			requireClose(t, bignumber.NewBig("87978806004077000000"), out)
		}
	}
}

// TestPaybackExceedsDebt_SequenceOk pins that a slightly smaller 6-swap route (6x109 WETH) fully
// succeeds on chain, so the fix must not over-reject it.
func TestPaybackExceedsDebt_SequenceOk(t *testing.T) {
	t.Parallel()
	weth := "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"
	s := newArbWstEthWethSim(t)
	for i := 0; i < 6; i++ {
		_, err := quoteAndApply(s, weth, bignumber.NewBig("109000000000000000000"))
		require.NoError(t, err, "step %d of 6x109 WETH succeeds on chain", i+1)
	}
}
