package dexT1

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// wbits extracts n bits of w starting at shift.
func wbits(w *big.Int, shift, n uint) *big.Int {
	mask := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), n), big.NewInt(1))
	return new(big.Int).And(new(big.Int).Rsh(w, shift), mask)
}

// Edge cases found by the multi-chain fork comparison: zero expand duration, zero user words with
// zero operate legs, and non-zero operate on an all-zero word (UserNotDefined on-chain).
func TestChainState_EvolveZeroWords(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t)

	// borrow word with a base limit but expandDuration 0 and no borrow yet: the chain returns the
	// base limit before ever dividing by the duration.
	base := new(big.Int).Lsh(big.NewInt(1000), 57) // exactly representable with a 10-bit coefficient
	bv := toU256(base)
	packed := fpack(&bv, 10, false)
	var word uint256.Int
	word.Lsh(&packed, 200)
	cs := sim.ChainState.clone()
	cs.UserBorrowWord0 = word.ToBig()
	tok, ok := decodeFastToken(cs, 0)
	require.True(t, ok)
	lim, ok := fBorrowBefore(&tok, new(uint256.Int), 100)
	require.True(t, ok)
	require.Equal(t, base, lim.ToBig())

	// fully-zero (unconfigured / smart-debt-off) borrow word has expandDuration 0: must not divide by
	// zero, and yields a 0 limit (chain never expands an unconfigured borrow side).
	cs.UserBorrowWord0 = new(big.Int)
	tok, ok = decodeFastToken(cs, 0)
	require.True(t, ok)
	lim, ok = fBorrowBefore(&tok, new(uint256.Int), 100)
	require.True(t, ok)
	require.Zero(t, lim.Sign())

	// non-zero operate on an all-zero word reverts UserNotDefined on-chain
	_, _, err := fBorrowWord(&tok, uint256.NewInt(1), true, 100)
	require.ErrorIs(t, err, ErrUserNotDefined)
	cs.UserSupplyWord0 = new(big.Int)
	tok, ok = decodeFastToken(cs, 0)
	require.True(t, ok)
	_, _, err = fSupplyWord(&tok, uint256.NewInt(1), false, 100)
	require.ErrorIs(t, err, ErrUserNotDefined)

	// operate skips zero-amount legs on-chain: a zero borrow word with zero payback must be left
	// untouched, not evolved or rejected.
	cs = sim.ChainState.clone()
	cs.UserBorrowWord0 = new(big.Int)
	_, err = cs.evolveFast(true, big.NewInt(1e18), big.NewInt(1e18), new(big.Int), new(big.Int), big.NewInt(1e18))
	require.NoError(t, err)
}

// Before the old-module fix every bsc quote failed with TokenDecimalsOutOfRange: minOperateAmount
// read the threshold field (10) as token decimals. The old module has no such check.
func TestEvolve_BscOldModule_QuoteSucceeds(t *testing.T) {
	t.Parallel()
	for _, fx := range []string{bscFixture0, bscFixture1} {
		ep := bscSetPauseMode(t, bscPool(t, fx), 0)
		sim, err := NewPoolSimulator(ep)
		require.NoError(t, err)
		res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: ep.Tokens[0].Address, Amount: big.NewInt(1e15)},
			TokenOut:      ep.Tokens[1].Address,
		})
		require.NoError(t, err)
		assert.Positive(t, res.TokenAmountOut.Amount.Sign())
	}
}

// The bsc snapshots carry pause mode 2 (all operations paused) in their user words, so the chain
// rejects every swap with 11002. Modes 1 (withdraw/payback) and 3 (supply/borrow) each pause one
// direction; a swap operates both directions, so every mode rejects both swap directions.
func TestEvolve_UserPaused(t *testing.T) {
	t.Parallel()
	for _, fx := range []string{bscFixture0, bscFixture1} {
		for _, mode := range []int64{1, 2, 3} {
			ep := bscSetPauseMode(t, bscPool(t, fx), mode)
			sim, err := NewPoolSimulator(ep)
			require.NoError(t, err)
			for _, dir := range []int{0, 1} {
				_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: ep.Tokens[dir].Address, Amount: big.NewInt(1e15)},
					TokenOut:      ep.Tokens[1-dir].Address,
				})
				require.ErrorContains(t, err, "11002", "fixture mode=%d dir=%d", mode, dir)
			}
		}
	}
}

// The old module rounds the borrow exchange-price increase DOWN (no +den-1); with a forced elapsed
// time the two variants differ by 1 whenever the division has a remainder.
func TestOperatePrices_OldModuleFloorsBorrowIncrease(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture0)).clone()
	lastTs := wbits(cs.ConfigWord0, 58, 33).Int64()
	cs.Timestamp = lastTs + 999999
	rate := wbits(cs.ConfigWord0, 0, 16)
	bEx := wbits(cs.ConfigWord0, 155, 64)
	num := new(big.Int).Mul(new(big.Int).Mul(bEx, rate), big.NewInt(cs.Timestamp-lastTs))
	require.NotZero(t, new(big.Int).Mod(num, spyTimes1e4).Sign(), "test needs a fractional increase")
	wantFloor := new(big.Int).Add(bEx, new(big.Int).Div(num, spyTimes1e4))
	tok, ok := decodeFastToken(cs, 0)
	require.True(t, ok)
	_, bEx0, ok := fExchangePrices(&tok, cs.Timestamp, false)
	require.True(t, ok)
	require.Equal(t, wantFloor, bEx0.ToBig())
	_, bExCeil, ok := fExchangePrices(&tok, cs.Timestamp, true)
	require.True(t, ok)
	require.Equal(t, new(big.Int).Add(wantFloor, big.NewInt(1)), bExCeil.ToBig())
}

// The old module floors the supply ratio when interest-free supply dominates; the new one rounds up.
func TestRatiosUtil_OldModuleFloorsSupplyRatio(t *testing.T) {
	t.Parallel()
	sRaw, sFree := uint256.NewInt(3), uint256.NewInt(7)
	one := uint256.NewInt(1)
	_, sRatioOld, _, ok := fRatiosUtil(sRaw, sFree, one, one, &fu1e12, &fu1e12, false)
	require.True(t, ok)
	_, sRatioNew, _, ok := fRatiosUtil(sRaw, sFree, one, one, &fu1e12, &fu1e12, true)
	require.True(t, ok)
	// sw=3e12 < sf=7e12: ratio = (3e12*1e4/7e12)<<1|1, floor vs ceil differ by 2 (one ratio step).
	require.Equal(t, uint64(2), sRatioNew-sRatioOld)
}

// _checkMaxOperateAmountRatio (UserModule__OperateAmountRatioExcess, 11017, liq_impl userModule
// main.sol): a withdraw/payback delta above 2^80 raw AND above half the existing total, or a
// deposit/borrow delta above 2^80 AND above 10,000x the existing total, reverts before the totals
// update. Both bounds are strict (>), and the 2^80 floor applies to every direction.

func ratioTotalsToken(total *uint256.Int, interest, supply bool) fastToken {
	var t fastToken
	t.sInterest, t.bInterest = interest, interest
	packed := fpack(total, 56, false)
	shift := uint(64)
	if interest {
		shift = 0
	}
	if !supply {
		shift += 128
	}
	t.totalsWord.Lsh(&packed, shift)
	switch {
	case supply && interest:
		t.pSRaw, t.tSRaw = packed, *total
	case supply:
		t.pSFree, t.tSFree = packed, *total
	case interest:
		t.pBRaw, t.tBRaw = packed, *total
	default:
		t.pBFree, t.tBFree = packed, *total
	}
	return t
}

func u2pow(n uint) *uint256.Int {
	var v uint256.Int
	v.Lsh(uint256.NewInt(1), n)
	return &v
}

func TestOperateRatio_WithdrawPaybackHalfTotal(t *testing.T) {
	t.Parallel()
	var delta, zero uint256.Int
	delta.Add(u2pow(80), uint256.NewInt(1)) // 2^80+1: above the raw floor
	for _, interest := range []bool{true, false} {
		for _, supply := range []bool{true, false} {
			// total 2^81 -> half 2^80 < delta -> revert 11017
			tk := ratioTotalsToken(u2pow(81), interest, supply)
			_, _, err := fTotalsWord(&tk, &delta, true, &zero, false)
			if !supply {
				_, _, err = fTotalsWord(&tk, &zero, false, &delta, true)
			}
			require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "interest=%v supply=%v", interest, supply)

			// total 2^82 -> half 2^81 >= delta -> ratio check passes
			tk = ratioTotalsToken(u2pow(82), interest, supply)
			_, _, err = fTotalsWord(&tk, &delta, true, &zero, false)
			if !supply {
				_, _, err = fTotalsWord(&tk, &zero, false, &delta, true)
			}
			require.NoError(t, err, "interest=%v supply=%v", interest, supply)
		}
	}
	// delta exactly 2^80 is NOT above the raw floor, even against a tiny total
	tk := ratioTotalsToken(u2pow(81), true, true)
	_, _, err := fTotalsWord(&tk, u2pow(80), true, &zero, false)
	require.NoError(t, err)
}

func TestOperateRatio_DepositBorrowTenThousandTimes(t *testing.T) {
	t.Parallel()
	var zero uint256.Int
	delta := u2pow(90) // > 2^80 and > 10000*2^76 (~2^89.29)
	for _, interest := range []bool{true, false} {
		for _, supply := range []bool{true, false} {
			tk := ratioTotalsToken(u2pow(76), interest, supply)
			_, _, err := fTotalsWord(&tk, delta, false, &zero, false)
			if !supply {
				_, _, err = fTotalsWord(&tk, &zero, false, delta, false)
			}
			require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "interest=%v supply=%v", interest, supply)
		}
	}
	// delta exactly 10000x the total is NOT above the bound
	tk := ratioTotalsToken(u2pow(76), true, true)
	var exact uint256.Int
	exact.Mul(u2pow(76), uint256.NewInt(10000))
	_, _, err := fTotalsWord(&tk, &exact, false, &zero, false)
	require.NoError(t, err)

	// delta above 10000x a tiny total but below the 2^80 raw floor passes
	tk = ratioTotalsToken(uint256.NewInt(1), true, true)
	_, _, err = fTotalsWord(&tk, u2pow(80), false, &zero, false)
	require.NoError(t, err)
}

// bsc's pre-2026 userModule (Sourcify-verified source) contains the identical
// _checkMaxOperateAmountRatio: same 11017 error, 2^80 floor, half/10000x bounds and constants.
// The check therefore applies to OldModule pools too; pin it on the real bsc fixture words.
func TestOperateRatio_OldModuleBscPool(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture1))
	require.True(t, cs.OldModule)
	var zero uint256.Int
	above := func(lim *uint256.Int) *uint256.Int {
		d := u2pow(80)
		if lim.Cmp(d) > 0 {
			d = new(uint256.Int).Set(lim)
		}
		d.AddUint64(d, 1)
		return d
	}
	for idx := range 2 {
		tk, ok := decodeFastToken(cs, idx)
		require.True(t, ok)
		sTotal, bTotal := &tk.tSFree, &tk.tBFree
		if tk.sInterest {
			sTotal = &tk.tSRaw
		}
		if tk.bInterest {
			bTotal = &tk.tBRaw
		}
		var half, tenK uint256.Int
		half.Rsh(sTotal, 1)
		tenK.Mul(sTotal, &fu1e4)                                        // unchecked on-chain: wraps mod 2^256
		_, _, err := fTotalsWord(&tk, above(&half), true, &zero, false) // withdraw
		require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "token%d withdraw", idx)
		_, _, err = fTotalsWord(&tk, above(&tenK), false, &zero, false) // deposit
		require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "token%d deposit", idx)
		half.Rsh(bTotal, 1)
		tenK.Mul(bTotal, &fu1e4)
		_, _, err = fTotalsWord(&tk, &zero, false, above(&half), true) // payback
		require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "token%d payback", idx)
		_, _, err = fTotalsWord(&tk, &zero, false, above(&tenK), false) // borrow
		require.ErrorIs(t, err, ErrOperateAmountRatioExcess, "token%d borrow", idx)
		// exactly 2^80 is not above the floor, even against a tiny total
		_, _, err = fTotalsWord(&tk, u2pow(80), true, &zero, false)
		require.NoError(t, err, "token%d at floor", idx)
	}
}

// evolveTotals must keep the original packed sub-word for every field whose delta is zero,
// and must not repack the borrow field (ROUND_UP +1 ulp) when its delta is zero.
func TestEvolveTotals_ZeroDeltaPreservesWord(t *testing.T) {
	t.Parallel()
	// non-zero interest-free supply (bits 64-127) and interest-free borrow (bits 192-255), each a
	// packed BigMath word with a non-zero exponent so a decode/repack round trip is lossy.
	sf, bf, br := toU256(bignumber.NewBig("123456789012345678901234567890")),
		toU256(bignumber.NewBig("987654321098765432109876543210")),
		toU256(bignumber.NewBig("555555555555555555555555555555"))
	pSFree, pBFree, pBRaw := fpack(&sf, 56, false), fpack(&bf, 56, true), fpack(&br, 56, true)
	var word, tmp uint256.Int
	word.Lsh(&pSFree, 64)
	tmp.Lsh(&pBRaw, 128)
	word.Or(&word, &tmp)
	tmp.Lsh(&pBFree, 192)
	word.Or(&word, &tmp)
	dSFree, _ := fdecode64(&pSFree)
	dBFree, _ := fdecode64(&pBFree)
	dBRaw, _ := fdecode64(&pBRaw)
	tk := fastToken{totalsWord: word, bInterest: true,
		pSFree: pSFree, tSFree: dSFree, pBFree: pBFree, tBFree: dBFree, pBRaw: pBRaw, tBRaw: dBRaw}
	var zero uint256.Int
	got, _, err := fTotalsWord(&tk, &zero, false, &zero, false)
	require.NoError(t, err)
	require.Equal(t, word.String(), got.String(), "zero deltas must return the identical packed word")
}

// A non-zero delta too small to change the packed totals word reverts OperateAmountInsufficient.
func TestEvolveTotals_InsufficientChangesWord(t *testing.T) {
	t.Parallel()
	// huge with-interest supply total (ulp >> 1), tiny delta
	sRaw := toU256(bignumber.NewBig("1000000000000000000000000000000"))
	pSRaw := fpack(&sRaw, 56, false)
	dSRaw, _ := fdecode64(&pSRaw)
	tk := fastToken{totalsWord: pSRaw, sInterest: true, pSRaw: pSRaw, tSRaw: dSRaw}
	var zero uint256.Int
	_, _, err := fTotalsWord(&tk, uint256.NewInt(1), false, &zero, false)
	require.ErrorIs(t, err, ErrOperateAmountInsufficient)
}

// The pool's _utilizationVerify (dexVariables2 bits 228/238) must reject when the stored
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

// A withdraw/borrow that pushes the stored utilization over the limit (after a config write)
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

// UserModule__OperateAmountTooSmall (11024). A tiny leg whose native operate amount is below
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

// A config whose decimals field is out of range (e.g. an unrewritten storage-threshold 10)
// reverts UserModule__TokenDecimalsOutOfRange (11026).
func TestMinOperateAmount_DecimalsOutOfRange(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t)
	cs := sim.ChainState.clone()
	// token0 decimals bits 44-48 = 10 (invalid)
	cs.ConfigWord0 = testSetBits(cs.ConfigWord0, new(big.Int).Not(new(big.Int).Lsh(big.NewInt(31), 44)), big.NewInt(10), 44)
	sim.ChainState = cs
	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[1], Amount: bignumber.NewBig("1000000000000000000")},
		TokenOut:      sim.Info.Tokens[0]})
	require.ErrorIs(t, err, ErrTokenDecimalsOutOfRange)
}

// 11024 must fire per leg: a tiny input leg rejects even when the output leg sits exactly at the
// minimum, and vice versa. Isolating each leg keeps a disabled check from hiding behind the other.
func TestEvolve_MinOperateAmountPerLeg(t *testing.T) {
	t.Parallel()
	cs := fixtureSim(t).ChainState.clone()
	tIn, ok := decodeFastToken(cs, 0)
	require.True(t, ok)
	tOut, ok := decodeFastToken(cs, 1)
	require.True(t, ok)
	require.False(t, tIn.minOp.IsZero())
	require.False(t, tOut.minOp.IsZero())
	zero := new(big.Int)
	_, err := cs.evolveFast(true, big.NewInt(1e18), big.NewInt(1), zero, tOut.minOp.ToBig(), zero)
	require.ErrorIs(t, err, ErrOperateAmountTooSmall, "tiny input leg, output leg at minimum")
	_, err = cs.evolveFast(true, big.NewInt(1e18), tIn.minOp.ToBig(), zero, big.NewInt(1), zero)
	require.ErrorIs(t, err, ErrOperateAmountTooSmall, "tiny output leg, input leg at minimum")
}

// A withdraw above the user's raw supply reverts InsufficientReserve inside evolveSupplyWord,
// before the totals ratio check; without the guard the subtraction wraps and a different error
// (OperateAmountRatioExcess) surfaces instead.
func TestEvolve_WithdrawAboveSupply(t *testing.T) {
	t.Parallel()
	cs := fixtureSim(t).ChainState.clone()
	tOut, ok := decodeFastToken(cs, 1)
	require.True(t, ok)
	require.False(t, tOut.supply.IsZero())
	_, err := cs.evolveFast(true, big.NewInt(1e18), new(big.Int), new(big.Int), u2pow(200).ToBig(), new(big.Int))
	require.ErrorIs(t, err, ErrInsufficientReserve)
}

// The old module reads the 14-bit storage-update threshold (10 on bsc) from config bits 44-57.
// The new-module default 20 must not replace it: a utilization change of 15 exceeds the stored
// threshold and writes the config word on-chain.
func TestEvolve_OldModuleThresholdDrivesConfigWrite(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture0))
	require.True(t, cs.OldModule)
	tok, ok := decodeFastToken(cs, 0)
	require.True(t, ok)
	require.Equal(t, wbits(cs.ConfigWord0, 44, 14).Uint64(), tok.threshold)
	var util uint256.Int
	util.SetUint64(tok.util + 15)
	_, wrote := fMaybeWriteConfig(&tok, tok.cfgLastTs, &util, tok.sRatio, tok.bRatio, &tok.sEx, &tok.bEx)
	require.True(t, wrote, "util delta 15 > stored threshold 10 must write config")
}

// The new module's threshold is a userModule immutable that differs per chain: 20 on ethereum,
// 10 on arbitrum/base/polygon/plasma (verified against the deployed impls). With the chain-read
// threshold 10 a utilization change of 15 writes the config word; the hardcoded 20 misses it.
func TestEvolve_NewModuleThresholdFromChainState(t *testing.T) {
	t.Parallel()
	cs := fixtureSim(t).ChainState.clone()
	require.False(t, cs.OldModule)
	cs.StorageUpdateThreshold = 10
	tok, ok := decodeFastToken(cs, 0)
	require.True(t, ok)
	require.Equal(t, uint64(10), tok.threshold)
	var util uint256.Int
	util.SetUint64(tok.util + 15)
	_, wrote := fMaybeWriteConfig(&tok, tok.cfgLastTs, &util, tok.sRatio, tok.bRatio, &tok.sEx, &tok.bEx)
	require.True(t, wrote, "util delta 15 > chain threshold 10 must write config")

	cs.StorageUpdateThreshold = 20
	tok, ok = decodeFastToken(cs, 0)
	require.True(t, ok)
	_, wrote = fMaybeWriteConfig(&tok, tok.cfgLastTs, &util, tok.sRatio, tok.bRatio, &tok.sEx, &tok.bEx)
	require.False(t, wrote, "util delta 15 <= ethereum threshold 20 must not write config")

	cs.StorageUpdateThreshold = 0 // snapshot tracked before the chain read existed
	tok, ok = decodeFastToken(cs, 0)
	require.True(t, ok)
	require.Equal(t, uint64(20), tok.threshold, "zero keeps the ethereum default")
}

// The pool-view borrow exchange price floors (liquidityCalcs.sol) while the Liquidity
// operate value ceils (liq_impl/.../liquidityCalcs.sol). After time passes the two differ by dust;
// reserve derivation must use the floored view value, and only the borrow side rounds up.
func TestBorrowPrice_FloorForViewCeilForOperate(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t)
	tok, ok := decodeFastToken(sim.ChainState, 0)
	require.True(t, ok)
	later := sim.ChainState.Timestamp + 100000 // time passed -> non-zero interest remainder
	sFloor, bFloor, okF := fExchangePrices(&tok, later, false)
	sCeil, bCeil, okC := fExchangePrices(&tok, later, true)
	require.True(t, okF && okC)
	require.Equal(t, sFloor, sCeil, "supply exchange price never rounds up")
	require.True(t, bCeil.Cmp(&bFloor) > 0, "ceil borrow price exceeds floored view price by dust")
	require.Equal(t, uint64(1), bCeil.Sub(&bCeil, &bFloor).Uint64(), "dust is exactly one wei-unit")
}
