package dexT1

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// Constants and the module-variant probe shared by the uint256 operate path (chain_evolve_fast.go)
// and the reserve derivation (chain_state.go). The big.Int port of the operate math lives in
// chain_evolve_big_test.go as the differential oracle's support; production runs uint256 only.

var (
	bI1e4  = bignumber.TenPowInt(4)
	bI1e31 = bignumber.TenPowInt(31)
	bI1e10 = bignumber.TenPowInt(10)

	secondsPerYear   = big.NewInt(365 * 86400)
	spyTimes1e4      = new(big.Int).Mul(secondsPerYear, bI1e4)
	spyTimes1e12     = new(big.Int).Mul(spyTimes1e4, bignumber.TenPowInt(8))
	storageThreshold = big.NewInt(20) // userModule STORAGE_UPDATE_THRESHOLD (mainMainnet)
	forceWriteAfter  = int64(86400)

	userSupplyKeepMask = bignumber.NewBig("0xC000000003FFFFFFFFFFFFFC0000000000000000000000000000000000000001")
	userBorrowKeepMask = bignumber.NewBig("0xfffffffffffffffffffffffc0000000000000000000000000000000000000001")
	configKeepMask     = bignumber.NewBig("0xfe000000000000000000000000000000000000000000000003fff0003fff0000")
)

func wbits(w *big.Int, shift, n uint) *big.Int {
	mask := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), n), big.NewInt(1))
	return new(big.Int).And(new(big.Int).Rsh(w, shift), mask)
}

// oldModuleConfig reports whether a config word uses the pre-2026 layout: bits 44-57 are the
// storage-update threshold, not token decimals (bits 44-48) + min-operate exponent (49-53). The new
// module reverts any operate unless the decimals field is in [6,18] and != 10, so a working new
// pool always has a valid decimals field there; an invalid value means the old layout.
func oldModuleConfig(config *big.Int) bool {
	d := wbits(config, 44, 5)
	return d.Cmp(big.NewInt(6)) < 0 || d.Cmp(big.NewInt(18)) > 0 || d.Cmp(big.NewInt(10)) == 0
}

// limits recomputes the resolver getDexLimits "available" amounts from the current chain state in
// uint256, capped by the Liquidity-layer token balance exactly as the resolver caps expandsTo
// (dexReserves/main.sol: balanceOf(LIQUIDITY), `if expandsTo > balanceLiquidity` -> set to it).
// TestChainStateLimitsMatchFixture asserts the recomputation matches the tracked values.
func (cs *ChainState) limits() DexLimits {
	mk := func(v *uint256.Int) TokenLimit {
		b := v.ToBig()
		return TokenLimit{Available: b, ExpandsTo: new(big.Int).Set(b), ExpandDuration: new(big.Int)}
	}
	t0, ok0 := decodeFastToken(cs, 0)
	t1, ok1 := decodeFastToken(cs, 1)
	if !ok0 || !ok1 {
		z := uint256.NewInt(0)
		return DexLimits{WithdrawableToken0: mk(z), WithdrawableToken1: mk(z), BorrowableToken0: mk(z), BorrowableToken1: mk(z)}
	}
	sEx0, bEx0, _ := fExchangePrices(&t0, cs.Timestamp, !cs.OldModule)
	sEx1, bEx1, _ := fExchangePrices(&t1, cs.Timestamp, !cs.OldModule)

	one := func(t *fastToken, sEx, bEx *uint256.Int) (w, b uint256.Int) {
		var totalS, totalB, tmp, maxUtilLiq, combined, maxUtilAmt uint256.Int
		big256.MulDivDown(&tmp, &t.tSRaw, sEx, &fu1e12)
		totalS.Add(&tmp, &t.tSFree)
		big256.MulDivDown(&tmp, &t.tBRaw, bEx, &fu1e12)
		totalB.Add(&tmp, &t.tBFree)
		maxUtilLiq.SetUint64(t.maxUtilLiq)
		combined = t.maxUtilDex
		if maxUtilLiq.Cmp(&combined) < 0 {
			combined = maxUtilLiq
		}
		big256.MulDivDown(&maxUtilAmt, &totalS, &combined, &fu1e4)
		if totalB.Cmp(&maxUtilAmt) < 0 {
			if t.maxUtilDex.Sign() > 0 {
				big256.MulDivDown(&tmp, &fu1e4, &totalB, &t.maxUtilDex)
				w = fsubClamped(&totalS, &tmp)
			}
			b.Sub(&maxUtilAmt, &totalB)
		}
		// user withdrawable / borrowable (resolver getUserSupplyData / getUserBorrowData)
		supplyRaw := t.supply
		wLimit, _ := fWithdrawBefore(t, &supplyRaw, cs.Timestamp-t.sLastTs)
		supplyN, wLimitN := supplyRaw, wLimit
		if t.sInterest {
			big256.MulDivDown(&supplyN, &supplyRaw, sEx, &fu1e12)
			big256.MulDivDown(&wLimitN, &wLimit, sEx, &fu1e12)
		}
		userW := fsubClamped(&supplyN, &wLimitN)
		if userW.Cmp(&w) < 0 {
			w = userW
		}
		borrowRaw := t.borrow
		bLimit, _ := fBorrowBefore(t, &borrowRaw, cs.Timestamp-t.bLastTs)
		borrowN, bLimitN := borrowRaw, bLimit
		if t.bInterest {
			big256.MulDivDown(&borrowN, &borrowRaw, bEx, &fu1e12)
			big256.MulDivDown(&bLimitN, &bLimit, bEx, &fu1e12)
		}
		userB := fsubClamped(&bLimitN, &borrowN)
		if userB.Cmp(&b) < 0 {
			b = userB
		}
		return w, b
	}
	w0, b0 := one(&t0, &sEx0, &bEx0)
	w1, b1 := one(&t1, &sEx1, &bEx1)
	capBalance := func(v uint256.Int, balance *big.Int) uint256.Int {
		if balance != nil {
			var bal uint256.Int
			if balance.Sign() >= 0 && !bal.SetFromBig(balance) && v.Cmp(&bal) > 0 {
				return bal
			}
		}
		return v
	}
	w0, b0 = capBalance(w0, cs.LiquidityBalance0), capBalance(b0, cs.LiquidityBalance0)
	w1, b1 = capBalance(w1, cs.LiquidityBalance1), capBalance(b1, cs.LiquidityBalance1)
	return DexLimits{
		WithdrawableToken0: mk(&w0), WithdrawableToken1: mk(&w1),
		BorrowableToken0: mk(&b0), BorrowableToken1: mk(&b1),
	}
}
