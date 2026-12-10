package dexT1

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

func fixtureSim(t *testing.T) *PoolSimulator {
	t.Helper()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(chainFixturePool), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

// Fix 2: evolveTotals must keep the original packed sub-word for every field whose delta is zero,
// and must not repack the borrow field (ROUND_UP +1 ulp) when its delta is zero.
func TestEvolveTotals_ZeroDeltaPreservesWord(t *testing.T) {
	t.Parallel()
	// non-zero interest-free supply (bits 64-127) and interest-free borrow (bits 192-255), each a
	// packed BigMath word with a non-zero exponent so a decode/repack round trip is lossy.
	sFree := bigMathPack(bignumber.NewBig("123456789012345678901234567890"), 56, false)
	bFree := bigMathPack(bignumber.NewBig("987654321098765432109876543210"), 56, true)
	word := new(big.Int).Lsh(sFree, 64)
	word.Or(word, new(big.Int).Lsh(bFree, 192))
	// also a with-interest borrow (bits 128-191) with exponent > 0
	bRaw := bigMathPack(bignumber.NewBig("555555555555555555555555555555"), 56, true)
	word.Or(word, new(big.Int).Lsh(bRaw, 128))

	got, err := evolveTotals(word, new(big.Int), new(big.Int), true, true)
	require.NoError(t, err)
	require.Equal(t, word.String(), got.String(), "zero deltas must return the identical packed word")
}

// Fix 2: a non-zero delta too small to change the packed totals word reverts OperateAmountInsufficient.
func TestEvolveTotals_InsufficientChangesWord(t *testing.T) {
	t.Parallel()
	// huge with-interest supply total (ulp >> 1), tiny delta
	sRaw := bigMathPack(bignumber.NewBig("1000000000000000000000000000000"), 56, false)
	word := new(big.Int).Set(sRaw)
	_, err := evolveTotals(word, big.NewInt(1), new(big.Int), true, true)
	require.ErrorIs(t, err, ErrOperateAmountInsufficient)
}

// Fix 1: the pool's _utilizationVerify (dexVariables2 bits 228/238) must reject when the stored
// liquidity-layer utilization of the OUT token is above the configured dex limit (< 100%).
func TestUtilizationVerify_StoredAboveLimit(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t)
	cs := sim.ChainState.clone()
	// limit just below the token1 config's ACTUAL stored utilization: at rest the stored util is
	// already above the dex limit. A tiny swap writes no config (util/ratio change below the storage
	// threshold), so the stored util persists above the limit -> 51011, exactly the on-chain comment
	// "can go slightly above the utilization limit if no update is written to storage".
	storedUtil := wbits(cs.ConfigWord1, 30, 14)
	cs.MaxUtilDex1 = new(big.Int).Sub(storedUtil, big.NewInt(1))
	sim.ChainState = cs
	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[0], Amount: bignumber.NewBig("1000000000000000")},
		TokenOut:      sim.Info.Tokens[1]})
	require.ErrorIs(t, err, ErrUtilizationCapReached)
}

// Fix 1: a withdraw/borrow that pushes the stored utilization over the limit (after a config write)
// must also reject.
func TestUtilizationVerify_PushedOverLimit(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t)
	cs := sim.ChainState.clone()
	storedUtil := wbits(cs.ConfigWord1, 30, 14)
	// limit equal to the current stored utilization: at rest it passes, a borrow that raises util rejects.
	cs.MaxUtilDex1 = new(big.Int).Set(storedUtil)
	sim.ChainState = cs
	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[0], Amount: bignumber.NewBig("10000000000000000000")},
		TokenOut:      sim.Info.Tokens[1]})
	require.ErrorIs(t, err, ErrUtilizationCapReached)
}

// Fix 3: CalcAmountIn leaves no NewChainState; UpdateBalance must drop the stale ChainState so the
// rest of the route uses the legacy path. CalcAmountIn -> UpdateBalance -> CalcAmountOut must equal
// the same sequence on a simulator that never had a ChainState.
func TestCalcAmountIn_UpdateBalance_LegacyContinuation(t *testing.T) {
	t.Parallel()
	outAmt := bignumber.NewBig("1000000000000000000")

	withCS := fixtureSim(t)
	resIn, err := withCS.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: withCS.Info.Tokens[1], Amount: outAmt},
		TokenIn:        withCS.Info.Tokens[0]})
	require.NoError(t, err)
	withCS.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  *resIn.TokenAmountIn,
		TokenAmountOut: pool.TokenAmount{Token: withCS.Info.Tokens[1], Amount: outAmt},
		SwapInfo:       resIn.SwapInfo,
	})
	require.Nil(t, withCS.ChainState, "stale ChainState must be cleared after a legacy (exact-out) update")
	gotNew, err := withCS.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: withCS.Info.Tokens[0], Amount: bignumber.NewBig("1000000000000000000")},
		TokenOut:      withCS.Info.Tokens[1]})
	require.NoError(t, err)

	legacy := fixtureSim(t)
	legacy.ChainState = nil
	resInL, err := legacy.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: legacy.Info.Tokens[1], Amount: outAmt},
		TokenIn:        legacy.Info.Tokens[0]})
	require.NoError(t, err)
	legacy.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  *resInL.TokenAmountIn,
		TokenAmountOut: pool.TokenAmount{Token: legacy.Info.Tokens[1], Amount: outAmt},
		SwapInfo:       resInL.SwapInfo,
	})
	gotLegacy, err := legacy.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: legacy.Info.Tokens[0], Amount: bignumber.NewBig("1000000000000000000")},
		TokenOut:      legacy.Info.Tokens[1]})
	require.NoError(t, err)
	require.Equal(t, gotLegacy.TokenAmountOut.Amount.String(), gotNew.TokenAmountOut.Amount.String())
}

// Fix 4: UserModule__OperateAmountTooSmall (11024). A tiny leg whose native operate amount is below
// the token's minimum (10^(decimals-6) for 18 decimals = 1e12) must reject, not quote.
func TestMinOperateAmount_TinyLeg(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t)
	// 1e12 wei ETH in: each revenueCut-scaled native leg is < 1e12 minimum -> 11024 on-chain.
	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[1], Amount: bignumber.NewBig("1000000000000")},
		TokenOut:      sim.Info.Tokens[0]})
	require.ErrorIs(t, err, ErrOperateAmountTooSmall)
}

// Fix 4: a config whose decimals field is out of range (e.g. an unrewritten storage-threshold 10)
// reverts UserModule__TokenDecimalsOutOfRange (11026).
func TestMinOperateAmount_DecimalsOutOfRange(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t)
	cs := sim.ChainState.clone()
	// token0 decimals bits 44-48 = 10 (invalid)
	cs.ConfigWord0 = setBits(cs.ConfigWord0, new(big.Int).Not(new(big.Int).Lsh(big.NewInt(31), 44)), big.NewInt(10), 44)
	sim.ChainState = cs
	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[1], Amount: bignumber.NewBig("1000000000000000000")},
		TokenOut:      sim.Info.Tokens[0]})
	require.ErrorIs(t, err, ErrTokenDecimalsOutOfRange)
}

// Fix 7: a failed liquidity sub-call leaves config0 = 0; Build must fail the pool closed instead of
// producing a ChainState that later divides by a zero exchange price.
func TestBuild_FailsClosedOnZeroConfig(t *testing.T) {
	t.Parallel()
	f := NewChainStateFetch()
	f.config1 = big.NewInt(1)
	f.pex.SupplyToken0ExchangePrice = big.NewInt(1)
	f.pex.BorrowToken0ExchangePrice = big.NewInt(1)
	f.pex.SupplyToken1ExchangePrice = big.NewInt(1)
	f.pex.BorrowToken1ExchangePrice = big.NewInt(1)
	f.timestamp = big.NewInt(1)
	// config0 left zero (failed read)
	_, err := f.Build(big.NewInt(3))
	require.Error(t, err, "zero config word must fail the refresh closed")
}

// Fix 5: an EXISTING pool listed before constants were cached has StaticExtra without Constants, so
// every refresh pays constantsView + a pinned second aggregate. After a refresh resolves the
// constants, PersistConstants must cache them into StaticExtra (preserving other fields) so the next
// refresh is a single aggregate. Without the fix the tracker never writes StaticExtra and this fails.
func TestPersistConstants_ExistingPoolConvergesToOneAggregate(t *testing.T) {
	t.Parallel()
	// existing-pool StaticExtra: resolver present, no Constants (the live wstETH_ETH_Pool shape).
	existing := `{"dexReservesResolver":"0xC93876C0EEd99645DD53937b25433e311881A27C","hasNative":true}`
	resolved := &PoolConstants{
		Liquidity:               "0x52aa899454998be5b000ad077a46bbe360f4e497",
		Token0:                  "0x7f39c581f595b53c5cb19bd0b3f8da6c935e2ca0",
		Token1:                  "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		SupplyToken0Slot:        "0xa893c3ab5c5189a9bd276b29d25998250798d4f72dbb029d43e23884b0119a5a",
		BorrowToken0Slot:        "0x2cd14670f8a9e59d7c072449b534cc4ec6d89953cf20c518ba36d7fbdd468baf",
		SupplyToken1Slot:        "0x236696efd8534ce144b358082d303ba190cad0c8d37e9f4802b2a5198019379b",
		BorrowToken1Slot:        "0xd943cec1dfc617bf9515058376abfab0217f98cce018735f02efd4abd3453ad8",
		ExchangePriceToken0Slot: "0xc24eaceff5753c99066a839532d708a8661af7a9b01d44d0cd915c53969eb725",
		ExchangePriceToken1Slot: "0xa1829a9003092132f585b6ccdd167c19fe9774dbdea4260287e8a8e8ca8185d7",
	}
	out, err := PersistConstants(existing, "0xC93876C0EEd99645DD53937b25433e311881A27C", resolved)
	require.NoError(t, err)
	var se StaticExtra
	require.NoError(t, json.Unmarshal([]byte(out), &se))
	require.NotNil(t, se.Constants, "refresh must cache constants so the next refresh is one aggregate")
	require.Equal(t, resolved, se.Constants)
	require.True(t, se.HasNative, "existing fields preserved")
	require.Equal(t, "0xC93876C0EEd99645DD53937b25433e311881A27C", se.DexReservesResolver)

	// idempotent: a pool that already cached constants is returned byte-for-byte unchanged.
	again, err := PersistConstants(out, "0xC93876C0EEd99645DD53937b25433e311881A27C", resolved)
	require.NoError(t, err)
	require.Equal(t, out, again)
}
