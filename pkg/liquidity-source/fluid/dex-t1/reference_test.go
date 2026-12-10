package dexT1

// Code frozen from the pre-round-9 quote path as the differential-test oracle. Test build only.

import (
	"math/big"
	"time"

	"github.com/holiman/uint256"
	"github.com/pkg/errors"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

var (
	refBI1e4  = bignumber.TenPowInt(4)
	refBI1e31 = bignumber.TenPowInt(31)
	refBI1e10 = bignumber.TenPowInt(10)

	refSecondsPerYear   = big.NewInt(365 * 86400)
	refSpyTimes1e4      = new(big.Int).Mul(refSecondsPerYear, refBI1e4)
	refSpyTimes1e12     = new(big.Int).Mul(refSpyTimes1e4, bignumber.TenPowInt(8))
	refStorageThreshold = big.NewInt(20) // userModule STORAGE_UPDATE_THRESHOLD (mainMainnet)
	refForceWriteAfter  = int64(86400)

	refUserSupplyKeepMask = bignumber.NewBig("0xC000000003FFFFFFFFFFFFFC0000000000000000000000000000000000000001")
	refUserBorrowKeepMask = bignumber.NewBig("0xfffffffffffffffffffffffc0000000000000000000000000000000000000001")
	refConfigKeepMask     = bignumber.NewBig("0xfe000000000000000000000000000000000000000000000003fff0003fff0000")

	ref2Pow80  = new(big.Int).Lsh(big.NewInt(1), 80)
	refMaxU256 = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
)

func refWbits(w *big.Int, shift, n uint) *big.Int {
	mask := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), n), big.NewInt(1))
	return new(big.Int).And(new(big.Int).Rsh(w, shift), mask)
}

// refDecode64 decodes a BigMathMinified word (8-bit exponent, mantissa above) without the interest flag.
func refDecode64(packed *big.Int) *big.Int {
	exp := new(big.Int).And(packed, big.NewInt(0xff))
	mant := new(big.Int).Rsh(packed, 8)
	return mant.Lsh(mant, uint(exp.Uint64()))
}

// refBigMathPack mirrors BigMathMinified.toBigNumber with an 8-bit exponent, returning the PACKED
// BigNumber ((coefficient << 8) | exponent) for storage in a packed word.
func refBigMathPack(v *big.Int, coeffBits uint, up bool) *big.Int {
	if v.Sign() <= 0 {
		return new(big.Int).Set(v)
	}
	exp := v.BitLen() - int(coeffBits)
	if exp < 0 {
		exp = 0
	}
	coeff := new(big.Int).Rsh(v, uint(exp))
	if up && exp > 0 {
		coeff.Add(coeff, big.NewInt(1))
		if coeff.BitLen() > int(coeffBits) {
			coeff.Lsh(big.NewInt(1), coeffBits-1)
			exp++
		}
	}
	packed := new(big.Int).Lsh(coeff, 8)
	return packed.Or(packed, big.NewInt(int64(exp)))
}

func refSetBits(w, keep, val *big.Int, shift uint) *big.Int {
	r := new(big.Int).And(w, keep)
	return r.Or(r, new(big.Int).Lsh(val, shift))
}

// refCalcExchangePrices ports LiquidityCalcs.refCalcExchangePrices. ceilBorrow selects the deployed
// Liquidity library variant (borrow increase rounded up); the pool's own view library rounds down.
func refCalcExchangePrices(config *big.Int, t0 int64, ceilBorrow bool) (supplyEx, borrowEx *big.Int) {
	supplyEx = refWbits(config, 91, 64)
	borrowEx = refWbits(config, 155, 64)
	rate := refWbits(config, 0, 16)
	lastTs := refWbits(config, 58, 33).Int64()
	dt := big.NewInt(t0 - lastTs)
	borrowRatio := refWbits(config, 234, 15)
	if dt.Sign() == 0 || rate.Sign() == 0 || borrowRatio.Cmp(big.NewInt(1)) == 0 {
		return supplyEx, borrowEx
	}
	num := new(big.Int).Mul(new(big.Int).Mul(borrowEx, rate), dt)
	if ceilBorrow {
		num.Add(num, new(big.Int).Sub(refSpyTimes1e4, big.NewInt(1)))
	}
	borrowEx = new(big.Int).Add(borrowEx, num.Div(num, refSpyTimes1e4))

	supplyRatio := refWbits(config, 219, 15)
	if supplyRatio.Cmp(big.NewInt(1)) == 0 {
		return supplyEx, borrowEx
	}
	util := refWbits(config, 30, 14)
	var temp *big.Int
	if supplyRatio.Bit(0) == 1 {
		r := new(big.Int).Rsh(supplyRatio, 1)
		temp = new(big.Int).Div(refBI1e31, r)
		temp = new(big.Int).Div(new(big.Int).Mul(util, new(big.Int).Add(bI1e27, temp)), refBI1e4)
	} else {
		r := new(big.Int).Rsh(supplyRatio, 1)
		temp = new(big.Int).Mul(new(big.Int).Mul(bI1e27, util), new(big.Int).Add(refBI1e4, r))
		temp.Div(temp, new(big.Int).Mul(refBI1e4, refBI1e4))
	}
	if borrowRatio.Bit(0) == 1 {
		r := new(big.Int).Rsh(borrowRatio, 1)
		borrowRatio = new(big.Int).Div(new(big.Int).Mul(r, bI1e27), new(big.Int).Add(refBI1e4, r))
	} else {
		r := new(big.Int).Rsh(borrowRatio, 1)
		borrowRatio = new(big.Int).Sub(bI1e27,
			new(big.Int).Div(new(big.Int).Mul(r, bI1e27), new(big.Int).Add(refBI1e4, r)))
	}
	temp = new(big.Int).Div(new(big.Int).Mul(new(big.Int).Mul(refBI1e4, temp), borrowRatio), refBI1e54)
	fee := refWbits(config, 16, 14)
	temp = new(big.Int).Mul(new(big.Int).Mul(rate, temp), new(big.Int).Sub(refBI1e4, fee))
	inc := new(big.Int).Mul(new(big.Int).Mul(supplyEx, temp), dt)
	supplyEx = new(big.Int).Add(supplyEx, inc.Div(inc, refSpyTimes1e12))
	return supplyEx, borrowEx
}

func refWithdrawLimitBefore(word, supply *big.Int, elapsed int64) *big.Int {
	prev := refDecode64(refWbits(word, 65, 64))
	if prev.Sign() == 0 {
		return prev
	}
	expandPercent := refWbits(word, 162, 14)
	maxW := new(big.Int).Div(new(big.Int).Mul(supply, expandPercent), refBI1e4)
	dur := refWbits(word, 176, 24)
	cur := new(big.Int)
	if dur.Sign() != 0 {
		temp := new(big.Int).Div(new(big.Int).Mul(maxW, big.NewInt(elapsed)), dur)
		if prev.Cmp(temp) > 0 {
			cur.Sub(prev, temp)
		}
	} else {
		cur.Set(prev)
	}
	minLimit := new(big.Int).Sub(supply, maxW)
	if minLimit.Cmp(cur) > 0 {
		cur = minLimit
	}
	return cur
}

func refBorrowLimitBefore(word, borrow *big.Int, elapsed int64) *big.Int {
	expandPercent := refWbits(word, 162, 14)
	maxExp := new(big.Int).Div(new(big.Int).Mul(borrow, expandPercent), refBI1e4)
	maxExpanded := new(big.Int).Add(borrow, maxExp)
	// chain order (liquidityCalcs.calcBorrowLimitBeforeOperate): expand, clamp to maxExpanded, then
	// raise to base, then cap at hard max. expandDuration is never 0 for a configured word; a zero
	// (unconfigured / smart-debt-off) word has dur 0 and no expansion, so the term is 0.
	dur := refWbits(word, 176, 24)
	cur := new(big.Int)
	if dur.Sign() != 0 {
		cur.Div(new(big.Int).Mul(maxExp, big.NewInt(elapsed)), dur)
	}
	cur.Add(cur, refDecode64(refWbits(word, 65, 64)))
	if cur.Cmp(maxExpanded) > 0 {
		cur = maxExpanded
	}
	base := refDecode64(refWbits(word, 200, 18))
	if cur.Cmp(base) < 0 {
		return base
	}
	max := refDecode64(refWbits(word, 218, 18))
	if cur.Cmp(max) > 0 {
		return max
	}
	return cur
}

func refWithdrawLimitAfter(word, supply, before *big.Int) *big.Int {
	base := refDecode64(refWbits(word, 200, 18))
	if supply.Cmp(base) < 0 {
		return new(big.Int)
	}
	expandPercent := refWbits(word, 162, 14)
	minLimit := new(big.Int).Sub(supply, new(big.Int).Div(new(big.Int).Mul(supply, expandPercent), refBI1e4))
	if minLimit.Cmp(before) > 0 {
		return minLimit
	}
	return before
}

func refBorrowLimitAfter(word, borrow, before *big.Int) *big.Int {
	expandPercent := refWbits(word, 162, 14)
	limit := new(big.Int).Add(borrow, new(big.Int).Div(new(big.Int).Mul(borrow, expandPercent), refBI1e4))
	base := refDecode64(refWbits(word, 200, 18))
	if limit.Cmp(base) < 0 {
		return base
	}
	max := refDecode64(refWbits(word, 218, 18))
	if limit.Cmp(max) > 0 {
		limit = max
	}
	if before.Cmp(limit) > 0 {
		return limit
	}
	return before
}

// refEvolveSupplyWord ports the storage-update part of userModule _supplyOrWithdraw (refLimits + decay).
// delta is the signed raw position change. Mirrors chain reverts as errors.
func refEvolveSupplyWord(word, delta *big.Int, t0 int64) (*big.Int, error) {
	if word.Sign() == 0 {
		return nil, ErrUserNotDefined
	}
	if userOpPaused(word, delta.Sign() > 0) {
		return nil, ErrUserPaused
	}
	supply := refDecode64(refWbits(word, 1, 64))
	decay := refDecode64(refWbits(word, 218, 26))
	durCPs := refWbits(word, 244, 10).Int64()
	lastTs := refWbits(word, 129, 33).Int64()
	if decay.Sign() > 0 {
		decayedCPs := (t0*10)/36 - (lastTs*10)/36
		if durCPs == 0 {
			decay = new(big.Int)
		} else if decayedCPs < durCPs {
			d := new(big.Int).Div(new(big.Int).Mul(decay, big.NewInt(decayedCPs)), big.NewInt(durCPs))
			decay = new(big.Int).Sub(decay, d)
			durCPs -= decayedCPs
		} else {
			decay = new(big.Int)
			durCPs = 0
		}
	}
	before := refWithdrawLimitBefore(word, supply, t0-lastTs)
	supply = new(big.Int).Add(supply, delta)
	if supply.Sign() < 0 {
		return nil, ErrInsufficientReserve
	}
	checkDecayExpansion := false
	if delta.Sign() < 0 {
		if supply.Cmp(before) < 0 {
			return nil, ErrInsufficientWithdrawable
		}
		if decay.Sign() > 0 {
			wAmt := new(big.Int).Neg(delta)
			if wAmt.Cmp(decay) > 0 {
				if before.Cmp(decay) > 0 {
					before = new(big.Int).Sub(before, decay)
				} else {
					before = new(big.Int)
				}
				decay = new(big.Int)
			} else {
				if before.Cmp(wAmt) > 0 {
					before = new(big.Int).Sub(before, wAmt)
				} else {
					before = new(big.Int)
				}
				decay = new(big.Int).Sub(decay, wAmt)
			}
			checkDecayExpansion = true
		}
	}
	after := refWithdrawLimitAfter(word, supply, before)
	if after.Sign() == 0 {
		decay = new(big.Int)
		durCPs = 0
	} else if before.Cmp(after) != 0 {
		if delta.Sign() > 0 {
			if before.Sign() == 0 {
				before = refDecode64(refWbits(word, 200, 18))
			}
			if after.Cmp(before) > 0 {
				newDecay := new(big.Int).Sub(after, before)
				durCPs = new(big.Int).Div(
					new(big.Int).Add(new(big.Int).Mul(big.NewInt(durCPs), decay),
						new(big.Int).Mul(big.NewInt(1000), newDecay)),
					new(big.Int).Add(decay, newDecay)).Int64()
				if durCPs < 80 {
					durCPs = 80
				}
				decay = new(big.Int).Add(decay, newDecay)
			} else {
				decay = new(big.Int)
				durCPs = 0
			}
		} else if checkDecayExpansion && after.Cmp(before) > 0 {
			decay = new(big.Int).Add(decay, new(big.Int).Sub(after, before))
		}
	}
	if decay.Cmp(big.NewInt(10)) < 0 {
		decay = new(big.Int)
		durCPs = 0
	} else {
		decay = refBigMathPack(decay, 18, false)
		if durCPs > 1000 {
			durCPs = 1000
		} else if durCPs == 0 {
			durCPs = 1
		}
	}
	packedSupply := refBigMathPack(supply, 56, false)
	if packedSupply.Cmp(refWbits(word, 1, 64)) == 0 {
		return nil, ErrOperateAmountInsufficient
	}
	packedLimit := refBigMathPack(after, 56, false)
	r := new(big.Int).And(word, refUserSupplyKeepMask)
	r.Or(r, new(big.Int).Lsh(packedSupply, 1))
	r.Or(r, new(big.Int).Lsh(packedLimit, 65))
	r.Or(r, new(big.Int).Lsh(big.NewInt(t0), 129))
	r.Or(r, new(big.Int).Lsh(decay, 218))
	r.Or(r, new(big.Int).Lsh(big.NewInt(durCPs), 244))
	return r, nil
}

// refEvolveBorrowWord ports the storage-update part of userModule _borrowOrPayback.
func refEvolveBorrowWord(word, delta *big.Int, t0 int64) (*big.Int, error) {
	if word.Sign() == 0 {
		return nil, ErrUserNotDefined
	}
	if userOpPaused(word, delta.Sign() > 0) {
		return nil, ErrUserPaused
	}
	borrow := refDecode64(refWbits(word, 1, 64))
	lastTs := refWbits(word, 129, 33).Int64()
	before := refBorrowLimitBefore(word, borrow, t0-lastTs)
	borrow = new(big.Int).Add(borrow, delta)
	if borrow.Sign() < 0 {
		return nil, ErrPaybackExceedsDebt
	}
	if delta.Sign() > 0 && borrow.Cmp(before) > 0 {
		return nil, ErrInsufficientBorrowable
	}
	after := refBorrowLimitAfter(word, borrow, before)
	packedBorrow := refBigMathPack(borrow, 56, true)
	if packedBorrow.Cmp(refWbits(word, 1, 64)) == 0 {
		return nil, ErrOperateAmountInsufficient
	}
	packedLimit := refBigMathPack(after, 56, false)
	r := new(big.Int).And(word, refUserBorrowKeepMask)
	r.Or(r, new(big.Int).Lsh(packedBorrow, 1))
	r.Or(r, new(big.Int).Lsh(packedLimit, 65))
	r.Or(r, new(big.Int).Lsh(big.NewInt(t0), 129))
	return r, nil
}

// refEvolveTotals updates the totalAmounts word with the raw deltas of one operate (supply first, then
// borrow). Only the field whose delta is non-zero is repacked (supply ROUND_DOWN, borrow ROUND_UP);
// every other field keeps its original packed sub-word byte-for-byte, exactly as the chain masks and
// ORs a single field. A non-zero delta that leaves the word unchanged reverts OperateAmountInsufficient.
func refEvolveTotals(word, supplyDelta, borrowDelta *big.Int, supplyInterest, borrowInterest bool) (*big.Int, error) {
	r := new(big.Int).Set(word)
	update := func(shift uint, delta *big.Int, up bool) error {
		packed := refWbits(r, shift, 64)
		existing := refDecode64(packed)
		// _checkMaxOperateAmountRatio (11017); the 10000x multiply is unchecked on-chain (wraps).
		lim := new(big.Int)
		if delta.Sign() < 0 {
			lim.Rsh(existing, 1)
		} else {
			lim.And(lim.Mul(existing, refBI1e4), refMaxU256)
		}
		if mag := new(big.Int).Abs(delta); mag.Cmp(ref2Pow80) > 0 && mag.Cmp(lim) > 0 {
			return ErrOperateAmountRatioExcess
		}
		v := new(big.Int).Add(existing, delta)
		if v.Sign() < 0 {
			v = new(big.Int)
		}
		np := refBigMathPack(v, 56, up)
		before := new(big.Int).Set(r)
		r.Xor(r, new(big.Int).Lsh(packed, shift))
		r.Or(r, new(big.Int).Lsh(np, shift))
		if r.Cmp(before) == 0 {
			return ErrOperateAmountInsufficient
		}
		return nil
	}
	if supplyDelta.Sign() != 0 {
		shift := uint(64)
		if supplyInterest {
			shift = 0
		}
		if err := update(shift, supplyDelta, false); err != nil {
			return nil, err
		}
	}
	if borrowDelta.Sign() != 0 {
		shift := uint(192)
		if borrowInterest {
			shift = 128
		}
		if err := update(shift, borrowDelta, true); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// refRatiosUtil ports the supplyRatio/borrowRatio/utilization computation of userModule operate, over
// amounts scaled by the exchange-price precision (1e12). ceilSupplyRatio selects the new module's
// round-up of the supply ratio when interest-free supply dominates; the old module rounds down.
func refRatiosUtil(sRaw, sFree, bRaw, bFree, sEx, bEx *big.Int, ceilSupplyRatio bool) (util, sRatio, bRatio *big.Int) {
	sw := new(big.Int).Mul(sRaw, sEx)
	sf := new(big.Int).Mul(sFree, refBI1e12)
	totalS := new(big.Int).Add(sf, sw)
	sRatio = new(big.Int)
	switch {
	case sw.Cmp(sf) > 0:
		sRatio.Lsh(new(big.Int).Div(new(big.Int).Mul(sf, refBI1e4), sw), 1)
	case sw.Cmp(sf) < 0:
		num := new(big.Int).Mul(sw, refBI1e4)
		if ceilSupplyRatio {
			num.Add(num, new(big.Int).Sub(sf, big.NewInt(1)))
		}
		sRatio.Or(new(big.Int).Lsh(new(big.Int).Div(num, sf), 1), big.NewInt(1))
	case totalS.Sign() > 0:
		sRatio.Lsh(refBI1e4, 1)
	}
	bw := new(big.Int).Mul(bRaw, bEx)
	bf := new(big.Int).Mul(bFree, refBI1e12)
	totalB := new(big.Int).Add(bf, bw)
	bRatio = new(big.Int)
	switch {
	case bw.Cmp(bf) > 0:
		bRatio.Lsh(new(big.Int).Div(new(big.Int).Mul(bf, refBI1e4), bw), 1)
	case bw.Cmp(bf) < 0:
		bRatio.Or(new(big.Int).Lsh(new(big.Int).Div(new(big.Int).Mul(bw, refBI1e4), bf), 1), big.NewInt(1))
	case totalB.Sign() > 0:
		bRatio.Lsh(refBI1e4, 1)
	}
	util = new(big.Int)
	if totalS.Sign() > 0 {
		util.Div(new(big.Int).Mul(totalB, refBI1e4), totalS)
	}
	return util, sRatio, bRatio
}

func refAbsDiff(a, b *big.Int) *big.Int {
	d := new(big.Int).Sub(a, b)
	return d.Abs(d)
}

// refMaybeWriteConfig ports the config storage-write trigger and update. The new borrow rate
// (calcBorrowRateFromUtilization) is not recomputed: within one block dt=0 afterwards, so the rate
// never affects prices; the tracker re-reads the real config at the next block. threshold is the
// module's storage-update threshold: immutable 20 on the new module, config bits 44-57 on the old.
func refMaybeWriteConfig(config *big.Int, t0 int64, util, sRatio, bRatio, sEx, bEx, threshold *big.Int) (*big.Int, bool) {
	lastTs := refWbits(config, 58, 33).Int64()
	write := t0 > lastTs+refForceWriteAfter
	if !write {
		write = refAbsDiff(util, refWbits(config, 30, 14)).Cmp(threshold) > 0
	}
	if !write {
		old := refWbits(config, 219, 15)
		if old.Bit(0) == sRatio.Bit(0) {
			write = refAbsDiff(new(big.Int).Rsh(old, 1), new(big.Int).Rsh(sRatio, 1)).Cmp(threshold) > 0
		} else {
			write = true
		}
	}
	if !write {
		old := refWbits(config, 234, 15)
		if old.Bit(0) == bRatio.Bit(0) {
			write = refAbsDiff(new(big.Int).Rsh(old, 1), new(big.Int).Rsh(bRatio, 1)).Cmp(threshold) > 0
		} else {
			write = true
		}
	}
	if !write {
		return config, false
	}
	rate := refWbits(config, 0, 16)
	r := new(big.Int).And(config, refConfigKeepMask)
	r.Or(r, rate)
	r.Or(r, new(big.Int).Lsh(util, 30))
	r.Or(r, new(big.Int).Lsh(big.NewInt(t0), 58))
	r.Or(r, new(big.Int).Lsh(sEx, 91))
	r.Or(r, new(big.Int).Lsh(bEx, 155))
	r.Or(r, new(big.Int).Lsh(sRatio, 219))
	r.Or(r, new(big.Int).Lsh(bRatio, 234))
	return r, true
}

type refTokenTotals struct {
	sRaw, sFree, bRaw, bFree *big.Int
}

func refDecodeTotals(word *big.Int) refTokenTotals {
	return refTokenTotals{
		sRaw:  refDecode64(refWbits(word, 0, 64)),
		sFree: refDecode64(refWbits(word, 64, 64)),
		bRaw:  refDecode64(refWbits(word, 128, 64)),
		bFree: refDecode64(new(big.Int).Rsh(word, 192)),
	}
}

func (cs *ChainState) refOperatePrices() (sEx0, bEx0, sEx1, bEx1 *big.Int) {
	ceil := !cs.OldModule
	sEx0, bEx0 = refCalcExchangePrices(cs.ConfigWord0, cs.Timestamp, ceil)
	sEx1, bEx1 = refCalcExchangePrices(cs.ConfigWord1, cs.Timestamp, ceil)
	return
}

// refOldModuleConfig reports whether a config word uses the pre-2026 layout: bits 44-57 are the
// storage-update threshold, not token decimals (bits 44-48) + min-operate exponent (49-53). The new
// module reverts any operate unless the decimals field is in [6,18] and != 10, so a working new
// pool always has a valid decimals field there; an invalid value means the old layout. All five bsc
// pools carry threshold 10 (0.1%) in that field.
func refOldModuleConfig(config *big.Int) bool {
	d := refWbits(config, 44, 5)
	return d.Cmp(big.NewInt(6)) < 0 || d.Cmp(big.NewInt(18)) > 0 || d.Cmp(big.NewInt(10)) == 0
}

// refLimits recomputes the resolver getDexLimits "available" amounts from the current chain state,
// capped by the Liquidity-layer token balance exactly as the resolver caps expandsTo
// (dexReserves/main.sol: balanceOf(LIQUIDITY), `if expandsTo > balanceLiquidity` -> set to it).
// The resolver leaves "available" uncapped, but within one block available == expandsTo here, and
// the chain cannot transfer more than the balance, so both are capped (errs tight, never loose).
// TestChainStateLimitsMatchFixture asserts the recomputation matches the tracked values.
func (cs *ChainState) refLimits() DexLimits {
	sEx0, bEx0, sEx1, bEx1 := cs.refOperatePrices()
	one := func(config, configs2, totalsWord, supplyWord, borrowWord, maxUtilDex, sEx, bEx *big.Int) (w, b *big.Int) {
		t := refDecodeTotals(totalsWord)
		totalS := new(big.Int).Add(new(big.Int).Div(new(big.Int).Mul(t.sRaw, sEx), refBI1e12), t.sFree)
		totalB := new(big.Int).Add(new(big.Int).Div(new(big.Int).Mul(t.bRaw, bEx), refBI1e12), t.bFree)
		maxUtilLiq := refBI1e4
		if config.Bit(249) == 1 {
			maxUtilLiq = refWbits(configs2, 0, 14)
		}
		combined := maxUtilDex
		if maxUtilLiq.Cmp(combined) < 0 {
			combined = maxUtilLiq
		}
		maxUtilAmt := new(big.Int).Div(new(big.Int).Mul(totalS, combined), refBI1e4)
		w, b = new(big.Int), new(big.Int)
		if totalB.Cmp(maxUtilAmt) < 0 {
			if maxUtilDex.Sign() > 0 {
				w.Sub(totalS, new(big.Int).Div(new(big.Int).Mul(refBI1e4, totalB), maxUtilDex))
				if w.Sign() < 0 {
					w = new(big.Int)
				}
			}
			b.Sub(maxUtilAmt, totalB)
		}
		// user withdrawable / borrowable (resolver getUserSupplyData / getUserBorrowData)
		supplyRaw := refDecode64(refWbits(supplyWord, 1, 64))
		sElapsed := cs.Timestamp - refWbits(supplyWord, 129, 33).Int64()
		wLimit := refWithdrawLimitBefore(supplyWord, supplyRaw, sElapsed)
		supplyN, wLimitN := supplyRaw, wLimit
		if supplyWord.Bit(0) == 1 {
			supplyN = new(big.Int).Div(new(big.Int).Mul(supplyRaw, sEx), refBI1e12)
			wLimitN = new(big.Int).Div(new(big.Int).Mul(wLimit, sEx), refBI1e12)
		}
		userW := new(big.Int).Sub(supplyN, wLimitN)
		if userW.Sign() < 0 {
			userW = new(big.Int)
		}
		if userW.Cmp(w) < 0 {
			w = userW
		}
		borrowRaw := refDecode64(refWbits(borrowWord, 1, 64))
		bElapsed := cs.Timestamp - refWbits(borrowWord, 129, 33).Int64()
		bLimit := refBorrowLimitBefore(borrowWord, borrowRaw, bElapsed)
		borrowN, bLimitN := borrowRaw, bLimit
		if borrowWord.Bit(0) == 1 {
			borrowN = new(big.Int).Div(new(big.Int).Mul(borrowRaw, bEx), refBI1e12)
			bLimitN = new(big.Int).Div(new(big.Int).Mul(bLimit, bEx), refBI1e12)
		}
		userB := new(big.Int).Sub(bLimitN, borrowN)
		if userB.Sign() < 0 {
			userB = new(big.Int)
		}
		if userB.Cmp(b) < 0 {
			b = userB
		}
		return w, b
	}
	w0, b0 := one(cs.ConfigWord0, cs.Configs2Word0, cs.TotalAmountsWord0, cs.UserSupplyWord0, cs.UserBorrowWord0, cs.MaxUtilDex0, sEx0, bEx0)
	w1, b1 := one(cs.ConfigWord1, cs.Configs2Word1, cs.TotalAmountsWord1, cs.UserSupplyWord1, cs.UserBorrowWord1, cs.MaxUtilDex1, sEx1, bEx1)
	capBalance := func(v, balance *big.Int) *big.Int {
		if balance != nil && v.Cmp(balance) > 0 {
			return new(big.Int).Set(balance)
		}
		return v
	}
	w0, b0 = capBalance(w0, cs.LiquidityBalance0), capBalance(b0, cs.LiquidityBalance0)
	w1, b1 = capBalance(w1, cs.LiquidityBalance1), capBalance(b1, cs.LiquidityBalance1)
	mk := func(v *big.Int) TokenLimit {
		return TokenLimit{Available: v, ExpandsTo: new(big.Int).Set(v), ExpandDuration: new(big.Int)}
	}
	return DexLimits{
		WithdrawableToken0: mk(w0), WithdrawableToken1: mk(w1),
		BorrowableToken0: mk(b0), BorrowableToken1: mk(b1),
	}
}

// refMinOperateAmount ports userModule _minOperateAmount: the token's config decimals (bits 44-48) must
// be in [6,18] and not the unrewritten value 10; the minimum native operate amount is 10^exponent
// (bits 49-53) when set, else 1e3 for <9 decimals or 10^(decimals-6) otherwise.
func refMinOperateAmount(config *big.Int) (*big.Int, error) {
	decimals := refWbits(config, 44, 5).Int64()
	if decimals < 6 || decimals > 18 || decimals == 10 {
		return nil, ErrTokenDecimalsOutOfRange
	}
	if exp := refWbits(config, 49, 5).Int64(); exp != 0 {
		return new(big.Int).Exp(big.NewInt(10), big.NewInt(exp), nil), nil
	}
	if decimals < 9 {
		return big.NewInt(1000), nil
	}
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(decimals-6), nil), nil
}

// refEvolve applies one swap's native deltas exactly as the two Liquidity operate calls do: user words
// (with limit/decay updates and chain reverts), total amounts, and config writes. Exchange-price
// conversions use the operate prices (borrow increase rounded up); the returned state's view prices
// reflect the config write so refDeriveReserves matches the pool's post-swap view. amountIn is the
// FULL native input: the pool transfers all of it to Liquidity (the revenueCut remainder stays
// there as revenue), while only the revenueCut-scaled deposit/payback credit the pool's position.
func (cs *ChainState) refEvolve(swap0To1 bool, amountIn, deposit, payback, outCol, outDebt *big.Int) (*ChainState, error) {
	n := cs.refClone()
	t0 := cs.Timestamp
	sEx0, bEx0, sEx1, bEx1 := cs.refOperatePrices()

	rawDelta := func(amt, ex *big.Int, interest, roundUp bool) *big.Int {
		if interest {
			return refNativeToRaw(amt, ex, roundUp)
		}
		return new(big.Int).Set(amt)
	}
	var sExIn, bExIn, sExOut, bExOut *big.Int
	var sWordIn, bWordIn, sWordOut, bWordOut, totalsIn, totalsOut *big.Int
	var sIntIn, bIntIn, sIntOut, bIntOut bool
	if swap0To1 {
		sExIn, bExIn, sExOut, bExOut = sEx0, bEx0, sEx1, bEx1
		sWordIn, bWordIn = cs.UserSupplyWord0, cs.UserBorrowWord0
		sWordOut, bWordOut = cs.UserSupplyWord1, cs.UserBorrowWord1
		totalsIn, totalsOut = cs.TotalAmountsWord0, cs.TotalAmountsWord1
		sIntIn, bIntIn, sIntOut, bIntOut = cs.Supply0Interest, cs.Borrow0Interest, cs.Supply1Interest, cs.Borrow1Interest
	} else {
		sExIn, bExIn, sExOut, bExOut = sEx1, bEx1, sEx0, bEx0
		sWordIn, bWordIn = cs.UserSupplyWord1, cs.UserBorrowWord1
		sWordOut, bWordOut = cs.UserSupplyWord0, cs.UserBorrowWord0
		totalsIn, totalsOut = cs.TotalAmountsWord1, cs.TotalAmountsWord0
		sIntIn, bIntIn, sIntOut, bIntOut = cs.Supply1Interest, cs.Borrow1Interest, cs.Supply0Interest, cs.Borrow0Interest
	}
	supIn := rawDelta(deposit, sExIn, sIntIn, false)
	payIn := rawDelta(payback, bExIn, bIntIn, false)
	wOut := rawDelta(outCol, sExOut, sIntOut, true)
	bOut := rawDelta(outDebt, bExOut, bIntOut, true)

	// UserModule__OperateAmountTooSmall / TokenDecimalsOutOfRange: each operate validates its config
	// decimals and rejects any non-zero leg whose NATIVE amount is below the token's minimum.
	// The old module (bsc) has neither check: its bits 44-57 are the storage-update threshold.
	if !cs.OldModule {
		minIn, err := refMinOperateAmount(refConfigOf(cs, swap0To1, true))
		if err != nil {
			return nil, err
		}
		if (deposit.Sign() != 0 && deposit.Cmp(minIn) < 0) || (payback.Sign() != 0 && payback.Cmp(minIn) < 0) {
			return nil, ErrOperateAmountTooSmall
		}
		minOut, err := refMinOperateAmount(refConfigOf(cs, swap0To1, false))
		if err != nil {
			return nil, err
		}
		if (outCol.Sign() != 0 && outCol.Cmp(minOut) < 0) || (outDebt.Sign() != 0 && outDebt.Cmp(minOut) < 0) {
			return nil, ErrOperateAmountTooSmall
		}
	}

	// operate(tokenIn): supply deposit, then borrow payback. operate skips zero-amount legs
	// on-chain, so a zero word with a zero delta must not be evolved (or rejected).
	newSIn, err := sWordIn, error(nil)
	if supIn.Sign() != 0 {
		newSIn, err = refEvolveSupplyWord(sWordIn, supIn, t0)
	}
	if err != nil {
		return nil, err
	}
	newBIn, err := bWordIn, error(nil)
	if payIn.Sign() != 0 {
		newBIn, err = refEvolveBorrowWord(bWordIn, new(big.Int).Neg(payIn), t0)
	}
	if err != nil {
		return nil, err
	}
	// operate(tokenOut): supply withdraw, then borrow.
	newSOut, err := sWordOut, error(nil)
	if wOut.Sign() != 0 {
		newSOut, err = refEvolveSupplyWord(sWordOut, new(big.Int).Neg(wOut), t0)
	}
	if err != nil {
		return nil, err
	}
	newBOut, err := bWordOut, error(nil)
	if bOut.Sign() != 0 {
		newBOut, err = refEvolveBorrowWord(bWordOut, bOut, t0)
	}
	if err != nil {
		return nil, err
	}
	newTotalsIn, err := refEvolveTotals(totalsIn, supIn, new(big.Int).Neg(payIn), sIntIn, bIntIn)
	if err != nil {
		return nil, err
	}
	newTotalsOut, err := refEvolveTotals(totalsOut, new(big.Int).Neg(wOut), bOut, sIntOut, bIntOut)
	if err != nil {
		return nil, err
	}

	finish := func(config, configs2, totals, sEx, bEx *big.Int, borrowDelta *big.Int) (*big.Int, *big.Int, *big.Int, error) {
		t := refDecodeTotals(totals)
		util, sRatio, bRatio := refRatiosUtil(t.sRaw, t.sFree, t.bRaw, t.bFree, sEx, bEx, !cs.OldModule)
		if borrowDelta.Sign() > 0 {
			maxUtil := refBI1e4
			if config.Bit(249) == 1 {
				maxUtil = refWbits(configs2, 0, 14)
			}
			if util.Cmp(maxUtil) > 0 {
				return nil, nil, nil, ErrInsufficientBorrowable
			}
		}
		threshold := refStorageThreshold
		if cs.OldModule {
			threshold = refWbits(config, 44, 14)
		}
		newConfig, wrote := refMaybeWriteConfig(config, t0, util, sRatio, bRatio, sEx, bEx, threshold)
		if wrote {
			return newConfig, sEx, bEx, nil
		}
		vs, vb := refCalcExchangePrices(config, t0, false)
		return newConfig, vs, vb, nil
	}
	cfgIn, vsIn, vbIn, err := finish(refConfigOf(cs, swap0To1, true), refConfigs2Of(cs, swap0To1, true), newTotalsIn, sExIn, bExIn, new(big.Int).Neg(payIn))
	if err != nil {
		return nil, err
	}
	cfgOut, vsOut, vbOut, err := finish(refConfigOf(cs, swap0To1, false), refConfigs2Of(cs, swap0To1, false), newTotalsOut, sExOut, bExOut, bOut)
	if err != nil {
		return nil, err
	}

	// operate(tokenOut) transfer out: the chain reverts when the combined withdraw+borrow exceeds
	// the Liquidity layer's actual token balance (the cap the resolver applies to refLimits).
	amountOut := new(big.Int).Add(outCol, outDebt)
	balanceIn, balanceOut := cs.LiquidityBalance0, cs.LiquidityBalance1
	if !swap0To1 {
		balanceIn, balanceOut = cs.LiquidityBalance1, cs.LiquidityBalance0
	}
	if balanceOut != nil && amountOut.Cmp(balanceOut) > 0 {
		return nil, ErrInsufficientLiquidityBalance
	}

	// DexT1__LiquidityLayerTokenUtilizationCapReached: after both operates, the pool checks the OUT
	// token's stored liquidity-layer utilization against its dex limit (dexVariables2 bits 228/238,
	// x10). Only enforced when the raw limit < 1000 (i.e. < 100%); the stored utilization is the config
	// word's utilization field after the operate's config write (coreHelpers.sol _utilizationVerify).
	maxUtilDex := cs.MaxUtilDex1
	if !swap0To1 {
		maxUtilDex = cs.MaxUtilDex0
	}
	if maxUtilDex.Cmp(refBI1e4) < 0 && refWbits(cfgOut, 30, 14).Cmp(maxUtilDex) > 0 {
		return nil, ErrUtilizationCapReached
	}
	if balanceIn != nil {
		balanceIn = new(big.Int).Add(balanceIn, amountIn)
	}
	if balanceOut != nil {
		balanceOut = new(big.Int).Sub(balanceOut, amountOut)
	}
	if swap0To1 {
		n.LiquidityBalance0, n.LiquidityBalance1 = balanceIn, balanceOut
	} else {
		n.LiquidityBalance1, n.LiquidityBalance0 = balanceIn, balanceOut
	}

	if swap0To1 {
		n.UserSupplyWord0, n.UserBorrowWord0, n.TotalAmountsWord0, n.ConfigWord0 = newSIn, newBIn, newTotalsIn, cfgIn
		n.UserSupplyWord1, n.UserBorrowWord1, n.TotalAmountsWord1, n.ConfigWord1 = newSOut, newBOut, newTotalsOut, cfgOut
		n.SupplyExPrice0, n.BorrowExPrice0, n.SupplyExPrice1, n.BorrowExPrice1 = vsIn, vbIn, vsOut, vbOut
		n.RawSupply0, n.RawBorrow0 = refDecode64(refWbits(newSIn, 1, 64)), refDecode64(refWbits(newBIn, 1, 64))
		n.RawSupply1, n.RawBorrow1 = refDecode64(refWbits(newSOut, 1, 64)), refDecode64(refWbits(newBOut, 1, 64))
	} else {
		n.UserSupplyWord1, n.UserBorrowWord1, n.TotalAmountsWord1, n.ConfigWord1 = newSIn, newBIn, newTotalsIn, cfgIn
		n.UserSupplyWord0, n.UserBorrowWord0, n.TotalAmountsWord0, n.ConfigWord0 = newSOut, newBOut, newTotalsOut, cfgOut
		n.SupplyExPrice1, n.BorrowExPrice1, n.SupplyExPrice0, n.BorrowExPrice0 = vsIn, vbIn, vsOut, vbOut
		n.RawSupply1, n.RawBorrow1 = refDecode64(refWbits(newSIn, 1, 64)), refDecode64(refWbits(newBIn, 1, 64))
		n.RawSupply0, n.RawBorrow0 = refDecode64(refWbits(newSOut, 1, 64)), refDecode64(refWbits(newBOut, 1, 64))
	}
	return n, nil
}

func refConfigOf(cs *ChainState, swap0To1, in bool) *big.Int {
	if swap0To1 == in {
		return cs.ConfigWord0
	}
	return cs.ConfigWord1
}

func refConfigs2Of(cs *ChainState, swap0To1, in bool) *big.Int {
	if swap0To1 == in {
		return cs.Configs2Word0
	}
	return cs.Configs2Word1
}

var (
	refBI1e12 = bignumber.TenPowInt(12)
	refBI1e50 = bignumber.TenPowInt(50)
	refBI1e54 = bignumber.TenPowInt(54)
	refBI1e25 = bignumber.TenPowInt(25)
	refBI2e27 = new(big.Int).Mul(big.NewInt(2), bI1e27)
)

// refLiquidityAdjusted mirrors _getLiquidityCollateral / _getLiquidityDebt: apply the exchange price when
// interest is on, then normalize from token decimals to the 1e12 adjusted decimals.
func refLiquidityAdjusted(raw, exchangePrice *big.Int, withInterest bool, decimals int64) *big.Int {
	v := new(big.Int).Set(raw)
	if withInterest {
		v.Mul(v, exchangePrice).Div(v, refBI1e12)
	}
	return refToAdjustedAmount(v, decimals)
}

// refCalculateReservesOutsideRange ports coreHelpers.sol _calculateReservesOutsideRange.
// Returns nil when the chain math would panic (zero divisor, negative square root).
func refCalculateReservesOutsideRange(gp, pa, rx, ry *big.Int) (xa, yb *big.Int) {
	p1 := new(big.Int).Sub(pa, gp)
	if p1.Sign() == 0 {
		return nil, nil
	}
	p2 := new(big.Int).Mul(gp, rx)
	p2.Add(p2, new(big.Int).Mul(ry, bI1e27)).Div(p2, new(big.Int).Mul(big.NewInt(2), p1))
	p3 := new(big.Int).Mul(rx, ry)
	if p3.Cmp(refBI1e50) < 0 {
		p3.Mul(p3, bI1e27).Div(p3, p1)
	} else {
		p3.Div(p3, p1).Mul(p3, bI1e27)
	}
	arg := new(big.Int).Add(p3, new(big.Int).Mul(p2, p2))
	if arg.Sign() < 0 {
		return nil, nil
	}
	xa = new(big.Int).Sqrt(arg)
	xa.Add(xa, p2)
	yb = new(big.Int).Mul(xa, gp)
	yb.Div(yb, bI1e27)
	return xa, yb
}

// refCalculateDebtReserves ports coreHelpers.sol _calculateDebtReserves.
// Returns nil when the chain math would panic (zero debt gives a 0/0 divisor).
func refCalculateDebtReserves(gp, pb, dx, dy *big.Int) (rx, ry, irx, iry *big.Int) {
	p1 := new(big.Int).Mul(dx, gp)
	p1.Sub(p1, new(big.Int).Mul(dy, bI1e27)).Quo(p1, refBI2e27) // Solidity int division truncates toward zero
	p2 := new(big.Int).Mul(dx, dy)
	if p2.Cmp(refBI1e50) < 0 {
		p2.Mul(p2, pb).Div(p2, bI1e27)
	} else {
		p2.Div(p2, bI1e27).Mul(p2, pb)
	}
	ry = new(big.Int).Sqrt(new(big.Int).Add(p2, new(big.Int).Mul(p1, p1)))
	ry.Add(ry, p1)
	if ry.Sign() <= 0 {
		return nil, nil, nil, nil
	}

	iry = new(big.Int).Mul(ry, bI1e27)
	iry.Sub(iry, new(big.Int).Mul(dx, pb))
	if iry.Sign() == 0 {
		return nil, nil, nil, nil
	}
	if ry.Cmp(refBI1e25) < 0 {
		iry = new(big.Int).Div(new(big.Int).Mul(new(big.Int).Mul(ry, ry), bI1e27), iry)
	} else {
		iry = new(big.Int).Div(new(big.Int).Mul(ry, ry), new(big.Int).Div(iry, bI1e27))
	}
	irx = new(big.Int).Div(new(big.Int).Mul(iry, dx), ry)
	irx.Sub(irx, dx)
	rx = new(big.Int).Div(new(big.Int).Mul(irx, dy), new(big.Int).Add(iry, dy))
	return rx, ry, irx, iry
}

// refDeriveReserves recomputes the adjusted collateral and debt reserves from raw Liquidity balances,
// exactly as the pool's getCollateralReserves / getDebtReserves do at a fixed price snapshot.
// Each side is derived only when its smart pool is enabled (dexVariables2 bits 0/1), mirroring
// main.sol L108/L146: a disabled side stays zero and its math is never run. Errors where the
// on-chain view would revert with an arithmetic panic (e.g. an enabled debt pool with no debt).
func (cs *ChainState) refDeriveReserves(dec0, dec1 int64) (CollateralReserves, DebtReserves, error) {
	zero := func() *big.Int { return new(big.Int) }
	col := CollateralReserves{
		Token0RealReserves: zero(), Token1RealReserves: zero(),
		Token0ImaginaryReserves: zero(), Token1ImaginaryReserves: zero(),
	}
	debt := DebtReserves{
		Token0Debt: zero(), Token1Debt: zero(),
		Token0RealReserves: zero(), Token1RealReserves: zero(),
		Token0ImaginaryReserves: zero(), Token1ImaginaryReserves: zero(),
	}

	if cs.ColEnabled {
		real0 := refLiquidityAdjusted(cs.RawSupply0, cs.SupplyExPrice0, cs.Supply0Interest, dec0)
		real1 := refLiquidityAdjusted(cs.RawSupply1, cs.SupplyExPrice1, cs.Supply1Interest, dec1)
		if cs.GeometricMean.Sign() == 0 {
			return CollateralReserves{}, DebtReserves{}, ErrReservesMathPanic
		}
		col = CollateralReserves{Token0RealReserves: real0, Token1RealReserves: real1}
		if cs.GeometricMean.Cmp(bI1e27) < 0 {
			xa, yb := refCalculateReservesOutsideRange(cs.GeometricMean, cs.UpperRange, real0, real1)
			if xa == nil {
				return CollateralReserves{}, DebtReserves{}, ErrReservesMathPanic
			}
			col.Token0ImaginaryReserves = new(big.Int).Add(xa, real0)
			col.Token1ImaginaryReserves = new(big.Int).Add(yb, real1)
		} else {
			if cs.LowerRange.Sign() == 0 {
				return CollateralReserves{}, DebtReserves{}, ErrReservesMathPanic
			}
			invGp := new(big.Int).Div(refBI1e54, cs.GeometricMean)
			invLower := new(big.Int).Div(refBI1e54, cs.LowerRange)
			xa, yb := refCalculateReservesOutsideRange(invGp, invLower, real1, real0)
			if xa == nil {
				return CollateralReserves{}, DebtReserves{}, ErrReservesMathPanic
			}
			col.Token1ImaginaryReserves = new(big.Int).Add(xa, real1)
			col.Token0ImaginaryReserves = new(big.Int).Add(yb, real0)
		}
	}

	if cs.DebtEnabled {
		debt0 := refLiquidityAdjusted(cs.RawBorrow0, cs.BorrowExPrice0, cs.Borrow0Interest, dec0)
		debt1 := refLiquidityAdjusted(cs.RawBorrow1, cs.BorrowExPrice1, cs.Borrow1Interest, dec1)
		debt = DebtReserves{Token0Debt: debt0, Token1Debt: debt1}
		if cs.GeometricMean.Cmp(bI1e27) < 0 {
			rx, ry, irx, iry := refCalculateDebtReserves(cs.GeometricMean, cs.LowerRange, debt0, debt1)
			if rx == nil {
				return CollateralReserves{}, DebtReserves{}, ErrReservesMathPanic
			}
			debt.Token0RealReserves, debt.Token1RealReserves = rx, ry
			debt.Token0ImaginaryReserves, debt.Token1ImaginaryReserves = irx, iry
		} else {
			if cs.UpperRange.Sign() == 0 {
				return CollateralReserves{}, DebtReserves{}, ErrReservesMathPanic
			}
			invGp := new(big.Int).Div(refBI1e54, cs.GeometricMean)
			invUpper := new(big.Int).Div(refBI1e54, cs.UpperRange)
			rx, ry, irx, iry := refCalculateDebtReserves(invGp, invUpper, debt1, debt0)
			if rx == nil {
				return CollateralReserves{}, DebtReserves{}, ErrReservesMathPanic
			}
			debt.Token1RealReserves, debt.Token0RealReserves = rx, ry
			debt.Token1ImaginaryReserves, debt.Token0ImaginaryReserves = irx, iry
		}
	}
	return col, debt, nil
}
func (cs *ChainState) refClone() *ChainState {
	if cs == nil {
		return nil
	}
	c := *cs
	c.RawSupply0 = new(big.Int).Set(cs.RawSupply0)
	c.RawSupply1 = new(big.Int).Set(cs.RawSupply1)
	c.RawBorrow0 = new(big.Int).Set(cs.RawBorrow0)
	c.RawBorrow1 = new(big.Int).Set(cs.RawBorrow1)
	for _, p := range []**big.Int{
		&c.UserSupplyWord0, &c.UserSupplyWord1, &c.UserBorrowWord0, &c.UserBorrowWord1,
		&c.ConfigWord0, &c.ConfigWord1, &c.TotalAmountsWord0, &c.TotalAmountsWord1,
		&c.Configs2Word0, &c.Configs2Word1, &c.MaxUtilDex0, &c.MaxUtilDex1,
		&c.LiquidityBalance0, &c.LiquidityBalance1,
	} {
		if *p != nil {
			*p = new(big.Int).Set(*p)
		}
	}
	return &c
}

// refNativeToRaw converts a native token amount to the raw (interest-bearing) position delta:
// amount * 1e12 / exchangePrice, rounded down for supply/payback and up for withdraw/borrow.
func refNativeToRaw(amount, exchangePrice *big.Int, roundUp bool) *big.Int {
	num := new(big.Int).Mul(amount, refBI1e12)
	if roundUp {
		num.Add(num, new(big.Int).Sub(exchangePrice, big.NewInt(1)))
	}
	return num.Div(num, exchangePrice)
}
func (s *PoolSimulator) refFeeAndRevenueCut() (feeFactor, revenueCut *big.Int) {
	if s.ChainState != nil && s.ChainState.Fee != nil {
		return new(big.Int).Sub(SixDecimals, s.ChainState.Fee), s.ChainState.RevenueCut
	}
	fee := new(big.Int).Set(s.Info.SwapFee)
	return new(big.Int).Sub(SixDecimals, fee), EightDecimals
}

func (s *PoolSimulator) refValidateAmountOut(swap0To1 bool, tokenAmountOut *big.Int) error {
	if tokenAmountOut.Cmp(s.GetReserves()[lo.Ternary(swap0To1, 1, 0)]) > 0 {
		return ErrInsufficientReserve
	}

	return nil
}
func refGetAmountOut(amountIn *big.Int, iReserveIn *big.Int, iReserveOut *big.Int) *big.Int {
	// Both numerator and denominator are scaled to 1e6 to factor in fee scaling.
	numerator := new(big.Int).Mul(amountIn, iReserveOut)
	denominator := new(big.Int).Add(iReserveIn, amountIn)

	// Using the swap formula: (AmountIn * iReserveY) / (iReserveX + AmountIn)
	return numerator.Div(numerator, denominator)
}
func refSwapRoutingIn(t *big.Int, x *big.Int, y *big.Int, x2 *big.Int, y2 *big.Int) *big.Int {
	if a, ok := refSwapRoutingIn256(t, x, y, x2, y2); ok {
		return a
	}
	return refSwapRoutingInBig(t, x, y, x2, y2)
}

// refSwapRoutingIn256 is refSwapRoutingInBig in uint256. It reports false when an input is negative or a
// product overflows 256 bits, and the caller then uses the unbounded big.Int version.
func refSwapRoutingIn256(t, x, y, x2, y2 *big.Int) (*big.Int, bool) {
	var ut, ux, uy, ux2, uy2 uint256.Int
	if t.Sign() < 0 || x.Sign() < 0 || y.Sign() < 0 || x2.Sign() < 0 || y2.Sign() < 0 ||
		ut.SetFromBig(t) || ux.SetFromBig(x) || uy.SetFromBig(y) || ux2.SetFromBig(x2) || uy2.SetFromBig(y2) {
		return nil, false
	}
	var xyRoot, x2y2Root, tmp, pos, neg uint256.Int
	if _, o := xyRoot.MulOverflow(&ux, &uy); o {
		return nil, false
	} else if _, o = xyRoot.MulOverflow(&xyRoot, u1e18); o {
		return nil, false
	} else if _, o = x2y2Root.MulOverflow(&ux2, &uy2); o {
		return nil, false
	} else if _, o = x2y2Root.MulOverflow(&x2y2Root, u1e18); o {
		return nil, false
	}
	xyRoot.Sqrt(&xyRoot)
	x2y2Root.Sqrt(&x2y2Root)
	// numerator = y2*xyRoot + t*xyRoot - y*x2y2Root, kept as pos - neg
	if _, o := pos.MulOverflow(&uy2, &xyRoot); o {
		return nil, false
	} else if _, o = tmp.MulOverflow(&ut, &xyRoot); o {
		return nil, false
	} else if _, o = pos.AddOverflow(&pos, &tmp); o {
		return nil, false
	} else if _, o = neg.MulOverflow(&uy, &x2y2Root); o {
		return nil, false
	}
	tmp.Add(&xyRoot, &x2y2Root) // denominator, at most 2^129
	if tmp.IsZero() {
		return nil, false
	}
	if pos.Cmp(&neg) >= 0 {
		pos.Sub(&pos, &neg)
		return pos.Div(&pos, &tmp).ToBig(), true
	}
	// big.Int.Div floors toward -inf for a positive divisor: -ceil(|numerator| / denominator)
	neg.Sub(&neg, &pos)
	var rem uint256.Int
	neg.DivMod(&neg, &tmp, &rem)
	if !rem.IsZero() {
		neg.AddUint64(&neg, 1)
	}
	r := neg.ToBig()
	return r.Neg(r), true
}

func refSwapRoutingInBig(t *big.Int, x *big.Int, y *big.Int, x2 *big.Int, y2 *big.Int) *big.Int {
	var xyRoot, x2y2Root big.Int
	xyRoot.Mul(x, y).Mul(&xyRoot, bI1e18).Sqrt(&xyRoot)
	x2y2Root.Mul(x2, y2).Mul(&x2y2Root, bI1e18).Sqrt(&x2y2Root)

	var tmp big.Int
	numerator := new(big.Int)
	numerator.Mul(y2, &xyRoot).Add(numerator, tmp.Mul(t, &xyRoot)).Sub(numerator, tmp.Mul(y, &x2y2Root))
	denominator := tmp.Add(&xyRoot, &x2y2Root)
	return numerator.Div(numerator, denominator)
}
func refVerifyToken0Reserves(token0Reserves *big.Int, token1Reserves *big.Int, price *big.Int) bool {
	numerator := new(big.Int).Mul(token1Reserves, bI1e27)
	denominator := new(big.Int).Mul(price, MinSwapLiquidity)
	return token0Reserves.Cmp(numerator.Div(numerator, denominator)) >= 0
}

/**
 * Checks if token1 reserves are sufficient compared to token0 reserves.
 * This helps prevent edge cases and ensures high precision in calculations.
 * @param {number} token0Reserves - The reserves of token0.
 * @param {number} token1Reserves - The reserves of token1.
 * @param {number} price - The current price used for calculation.
 * @returns {boolean} - Returns false if token1 reserves are too low, true otherwise.
 */
func refVerifyToken1Reserves(token0Reserves *big.Int, token1Reserves *big.Int, price *big.Int) bool {
	numerator := new(big.Int).Mul(token0Reserves, price)
	denominator := new(big.Int).Mul(bI1e27, MinSwapLiquidity)
	return token1Reserves.Cmp(numerator.Div(numerator, denominator)) >= 0
}
func refSwapInChain(swap0To1 bool, amountIn *big.Int, colRes *CollateralReserves, debtRes *DebtReserves,
	refLimits *DexLimits, inDecimals, outDecimals int64, centerPrice *big.Int, syncTime int64,
	feeFactor, revenueCut *big.Int, cs **ChainState, cow bool) (*big.Int, error) {
	t := refToAdjustedAmount(amountIn, inDecimals)
	if t.Cmp(SixDecimals) < 0 || amountIn.Cmp(TwoDecimals) < 0 || t.Cmp(bX96) > 0 || amountIn.Cmp(bX128) > 0 {
		return nil, ErrAmountInTooSmall
	}

	colReserves, debtReserves, currentLimits := *colRes, *debtRes, *refLimits
	var (
		colIIn, colIOut, debtIIn, debtIOut *big.Int
		colRealIn, colRealOut              *big.Int
		debtRealIn, debtRealOut            *big.Int
		borrowable, withdrawable           *big.Int
		tokenInDebt                        *big.Int
	)
	if swap0To1 {
		colIIn, colIOut = colReserves.Token0ImaginaryReserves, colReserves.Token1ImaginaryReserves
		debtIIn, debtIOut = debtReserves.Token0ImaginaryReserves, debtReserves.Token1ImaginaryReserves
		colRealIn, colRealOut = colReserves.Token0RealReserves, colReserves.Token1RealReserves
		debtRealIn, debtRealOut = debtReserves.Token0RealReserves, debtReserves.Token1RealReserves
		tokenInDebt = debtReserves.Token0Debt
		if *cs == nil {
			borrowable = refGetExpandedLimit(syncTime, currentLimits.BorrowableToken1)
			withdrawable = refGetExpandedLimit(syncTime, currentLimits.WithdrawableToken1)
		}
	} else {
		colIIn, colIOut = colReserves.Token1ImaginaryReserves, colReserves.Token0ImaginaryReserves
		debtIIn, debtIOut = debtReserves.Token1ImaginaryReserves, debtReserves.Token0ImaginaryReserves
		colRealIn, colRealOut = colReserves.Token1RealReserves, colReserves.Token0RealReserves
		debtRealIn, debtRealOut = debtReserves.Token1RealReserves, debtReserves.Token0RealReserves
		tokenInDebt = debtReserves.Token1Debt
		if *cs == nil {
			borrowable = refGetExpandedLimit(syncTime, currentLimits.BorrowableToken0)
			withdrawable = refGetExpandedLimit(syncTime, currentLimits.WithdrawableToken0)
		}
	}
	if *cs == nil {
		borrowable = refToAdjustedAmount(borrowable, outDecimals)
		withdrawable = refToAdjustedAmount(withdrawable, outDecimals)
	}

	colEnabled, debtEnabled := true, true
	if *cs != nil {
		colEnabled, debtEnabled = (*cs).ColEnabled, (*cs).DebtEnabled
	}
	zero := big.NewInt(0)
	if !colEnabled {
		colIIn, colIOut, colRealIn, colRealOut = zero, zero, zero, zero
	}
	if !debtEnabled {
		debtIIn, debtIOut, debtRealIn, debtRealOut = zero, zero, zero, zero
	}

	// 50% cap on the combined imaginary input reserves (main.sol L197-200), before routing.
	if half := new(big.Int).Add(colIIn, debtIIn); t.Cmp(half.Div(half, big.NewInt(2))) > 0 {
		return nil, ErrSwapInLimitingAmounts
	}

	var a *big.Int
	switch {
	case colEnabled && debtEnabled:
		a = refSwapRoutingIn(t, colIOut, colIIn, debtIOut, debtIIn)
	case debtEnabled:
		a = big.NewInt(-1)
	case colEnabled:
		a = new(big.Int).Add(t, bignumber.One)
	default:
		return nil, errors.New("no pools are enabled")
	}

	colAmt, debtAmt := new(big.Int), new(big.Int)
	switch {
	case a.Sign() > 0 && a.Cmp(t) < 0:
		colAmt.Set(a)
		debtAmt.Sub(t, a)
	case a.Cmp(t) >= 0:
		colAmt.Set(t)
	default:
		debtAmt.Set(t)
	}

	feeMul := func(amt *big.Int) *big.Int {
		return new(big.Int).Div(new(big.Int).Mul(amt, feeFactor), SixDecimals)
	}
	outCol, outDebt := new(big.Int), new(big.Int)
	if colAmt.Sign() > 0 {
		outCol = refGetAmountOut(feeMul(colAmt), colIIn, colIOut)
	}
	if debtAmt.Sign() > 0 {
		outDebt = refGetAmountOut(feeMul(debtAmt), debtIIn, debtIOut)
	}

	depositScaled := new(big.Int).Div(new(big.Int).Mul(colAmt, revenueCut), EightDecimals)
	paybackScaled := new(big.Int).Div(new(big.Int).Mul(debtAmt, revenueCut), EightDecimals)

	depositNative := refFromAdjustedAmount(depositScaled, inDecimals)
	paybackNative := refFromAdjustedAmount(paybackScaled, inDecimals)
	outColNative := refFromAdjustedAmount(outCol, outDecimals)
	outDebtNative := refFromAdjustedAmount(outDebt, outDecimals)

	// Liquidity operate(tokenIn) payback underflow (Panic 0x11). With ChainState the exact check
	// happens inside refEvolve (raw position subtraction at the operate exchange price).
	if debtAmt.Sign() > 0 && *cs == nil && tokenInDebt != nil && paybackScaled.Cmp(tokenInDebt) > 0 {
		return nil, ErrPaybackExceedsDebt
	}

	if outCol.Cmp(colRealOut) > 0 || outDebt.Cmp(debtRealOut) > 0 {
		return nil, ErrInsufficientReserve
	}

	// per-leg TokenReservesTooLow check uses the FULL (pre-revenueCut) input (main.sol L254-287).
	if colAmt.Sign() > 0 && !refVerifyReserves(swap0To1, colRealIn, colRealOut, colAmt, outCol, centerPrice) {
		return nil, ErrVerifyReservesRatiosInvalid
	}
	if debtAmt.Sign() > 0 && !refVerifyReserves(swap0To1, debtRealIn, debtRealOut, debtAmt, outDebt, centerPrice) {
		return nil, ErrVerifyReservesRatiosInvalid
	}

	newPrice, err := refCheckPriceDiff(swap0To1, colIIn, colIOut, debtIIn, debtIOut,
		depositScaled, paybackScaled, outCol, outDebt, *cs, centerPrice)
	if err != nil {
		return nil, err
	}

	// Liquidity operate(tokenOut): withdraw then borrow refLimits. With ChainState the exact user-limit
	// and utilization checks happen inside refEvolve, in chain order.
	if *cs == nil {
		if outCol.Cmp(withdrawable) > 0 {
			return nil, ErrInsufficientWithdrawable
		}
		if outDebt.Cmp(borrowable) > 0 {
			return nil, ErrInsufficientBorrowable
		}
	}

	amountOut := new(big.Int).Add(outColNative, outDebtNative)
	if amountOut.Sign() <= 0 {
		return nil, ErrInvalidAmountOut
	}

	// ---- reserve / limit evolution (copy-on-write) ----
	if *cs != nil {
		next, err := (*cs).refEvolve(swap0To1, amountIn, depositNative, paybackNative, outColNative, outDebtNative)
		if err != nil {
			return nil, err
		}
		if next.OracleLastPrice != nil {
			refEvolveOracle(next, newPrice, centerPrice)
		}
		// Only the evolved ChainState is carried; the sqrt-heavy reserve derivation and limit
		// expansion are deferred to UpdateBalance (quotes vastly outnumber state updates).
		*cs = next
	} else {
		if cow {
			*colRes = colReserves.Clone()
			*debtRes = debtReserves.Clone()
		}
		refApplyLegacyDelta(swap0To1, depositScaled, paybackScaled, outCol, outDebt, colRes, debtRes)

		if cow {
			if swap0To1 {
				refLimits.WithdrawableToken1 = currentLimits.WithdrawableToken1.Clone()
				refLimits.BorrowableToken1 = currentLimits.BorrowableToken1.Clone()
			} else {
				refLimits.WithdrawableToken0 = currentLimits.WithdrawableToken0.Clone()
				refLimits.BorrowableToken0 = currentLimits.BorrowableToken0.Clone()
			}
		}
		if swap0To1 {
			refSubLimit(&refLimits.WithdrawableToken1, outColNative)
			refSubLimit(&refLimits.BorrowableToken1, outDebtNative)
		} else {
			refSubLimit(&refLimits.WithdrawableToken0, outColNative)
			refSubLimit(&refLimits.BorrowableToken0, outDebtNative)
		}
	}

	return amountOut, nil
}

func refSubLimit(l *TokenLimit, amount *big.Int) {
	l.Available = new(big.Int).Sub(l.Available, amount)
	l.ExpandsTo = new(big.Int).Sub(l.ExpandsTo, amount)
}

// refVerifyReserves mirrors _verifyToken0/1Reserves on the post-swap REAL reserves of one leg
// (main.sol L254-287): tokenIn real grows by the full leg input, tokenOut real shrinks by the leg output.
func refVerifyReserves(swap0To1 bool, realIn, realOut, amtIn, amtOut, centerPrice *big.Int) bool {
	newIn := new(big.Int).Add(realIn, amtIn)
	newOut := new(big.Int).Sub(realOut, amtOut)
	if swap0To1 {
		return refVerifyToken1Reserves(newIn, newOut, centerPrice)
	}
	return refVerifyToken0Reserves(newOut, newIn, centerPrice)
}

// refCheckPriceDiff is the big.Int oracle of checkSwapPriceU: it returns the post-swap pool price and
// applies the exact stored-oracle bound when the dexVariables snapshot is tracked, else the
// conservative 5% pool-price bound.
func refCheckPriceDiff(swap0To1 bool, colIIn, colIOut, debtIIn, debtIOut, depositScaled, paybackScaled, outCol, outDebt *big.Int,
	cs *ChainState, centerPrice *big.Int) (*big.Int, error) {
	oldPrice, newPrice := new(big.Int), new(big.Int)
	iIn, iOut, scaled, out := colIIn, colIOut, depositScaled, outCol
	if depositScaled.Cmp(paybackScaled) <= 0 {
		iIn, iOut, scaled, out = debtIIn, debtIOut, paybackScaled, outDebt
	}
	if iIn.Sign() == 0 || iOut.Sign() == 0 || out.Cmp(iOut) > 0 {
		return newPrice, ErrReservesMathPanic
	}
	if swap0To1 {
		oldPrice.Div(oldPrice.Mul(iOut, bI1e27), iIn)
		newPrice.Div(newPrice.Mul(newPrice.Sub(iOut, out), bI1e27), new(big.Int).Add(iIn, scaled))
	} else {
		oldPrice.Div(oldPrice.Mul(iIn, bI1e27), iOut)
		den := new(big.Int).Sub(iOut, out)
		if den.Sign() == 0 {
			return newPrice, ErrReservesMathPanic
		}
		newPrice.Div(newPrice.Mul(newPrice.Add(iIn, scaled), bI1e27), den)
	}

	if cs != nil && cs.OracleLastPrice != nil {
		storedOld := cs.OracleLastPrice
		if cs.Timestamp-cs.OracleLastSwapTime == 0 && cs.oracleEvolved {
			if err := refCenterPriceCheck(centerPrice, cs.OracleCenterPrice); err != nil {
				return newPrice, err
			}
			storedOld = cs.OracleOlderPrice
		}
		return newPrice, refOraclePriceCheck(storedOld, newPrice)
	}

	priceDiff := new(big.Int).Abs(new(big.Int).Sub(oldPrice, newPrice))
	maxPriceDiff := new(big.Int).Div(new(big.Int).Mul(oldPrice, MaxPriceDiff), TwoDecimals)
	if priceDiff.Cmp(maxPriceDiff) > 0 {
		return newPrice, ErrInsufficientMaxPrice
	}
	return newPrice, nil
}

func refOraclePriceCheck(oldPrice, newPrice *big.Int) error {
	if newPrice.Sign() == 0 {
		return ErrReservesMathPanic
	}
	ratio := new(big.Int).Div(new(big.Int).Mul(oldPrice, bI1e18), newPrice)
	priceDiff := new(big.Int).Sub(bI1e18, ratio)
	if priceDiff.Cmp(big.NewInt(5e16)) > 0 || priceDiff.Cmp(big.NewInt(-5e16)) < 0 {
		return ErrOracleUpdateHugeSwapDiff
	}
	return nil
}

func refCenterPriceCheck(centerPrice, oldCenter *big.Int) error {
	lo := new(big.Int).Div(new(big.Int).Mul(oldCenter, big.NewInt(1e8-1)), big.NewInt(1e8))
	hi := new(big.Int).Div(new(big.Int).Mul(oldCenter, big.NewInt(1e8+1)), big.NewInt(1e8))
	if centerPrice.Cmp(lo) < 0 || centerPrice.Cmp(hi) > 0 {
		return ErrCenterPriceOutOfRange
	}
	return nil
}

func refCompressDecode(v *big.Int) *big.Int {
	exp := v.BitLen() - 32
	if exp <= 0 {
		return new(big.Int).Set(v)
	}
	r := new(big.Int).Rsh(v, uint(exp))
	return r.Lsh(r, uint(exp))
}

func refEvolveOracle(cs *ChainState, newPrice, centerPrice *big.Int) {
	last := refCompressDecode(newPrice)
	if cs.Timestamp-cs.OracleLastSwapTime == 0 && cs.oracleEvolved {
		cs.OracleLastPrice = last
		return
	}
	cs.OracleOlderPrice = cs.OracleLastPrice
	cs.OracleLastPrice = last
	cs.OracleCenterPrice = refCompressDecode(centerPrice)
	cs.OracleLastSwapTime = cs.Timestamp
	cs.oracleEvolved = true
}

// refApplyLegacyDelta is the approximate reserve shift used when raw Liquidity balances are not tracked
// (synthetic fixtures): imaginary reserves move by the same adjusted delta as the real reserves.
func refApplyLegacyDelta(swap0To1 bool, deposit, payback, outCol, outDebt *big.Int, colRes *CollateralReserves, debtRes *DebtReserves) {
	if swap0To1 {
		colRes.Token0RealReserves.Add(colRes.Token0RealReserves, deposit)
		colRes.Token0ImaginaryReserves.Add(colRes.Token0ImaginaryReserves, deposit)
		colRes.Token1RealReserves.Sub(colRes.Token1RealReserves, outCol)
		colRes.Token1ImaginaryReserves.Sub(colRes.Token1ImaginaryReserves, outCol)
		if debtRes.Token0Debt != nil {
			debtRes.Token0Debt.Sub(debtRes.Token0Debt, payback)
		}
		if debtRes.Token1Debt != nil {
			debtRes.Token1Debt.Add(debtRes.Token1Debt, outDebt)
		}
		debtRes.Token0RealReserves.Add(debtRes.Token0RealReserves, payback)
		debtRes.Token0ImaginaryReserves.Add(debtRes.Token0ImaginaryReserves, payback)
		debtRes.Token1RealReserves.Sub(debtRes.Token1RealReserves, outDebt)
		debtRes.Token1ImaginaryReserves.Sub(debtRes.Token1ImaginaryReserves, outDebt)
	} else {
		colRes.Token1RealReserves.Add(colRes.Token1RealReserves, deposit)
		colRes.Token1ImaginaryReserves.Add(colRes.Token1ImaginaryReserves, deposit)
		colRes.Token0RealReserves.Sub(colRes.Token0RealReserves, outCol)
		colRes.Token0ImaginaryReserves.Sub(colRes.Token0ImaginaryReserves, outCol)
		if debtRes.Token1Debt != nil {
			debtRes.Token1Debt.Sub(debtRes.Token1Debt, payback)
		}
		if debtRes.Token0Debt != nil {
			debtRes.Token0Debt.Add(debtRes.Token0Debt, outDebt)
		}
		debtRes.Token1RealReserves.Add(debtRes.Token1RealReserves, payback)
		debtRes.Token1ImaginaryReserves.Add(debtRes.Token1ImaginaryReserves, payback)
		debtRes.Token0RealReserves.Sub(debtRes.Token0RealReserves, outDebt)
		debtRes.Token0ImaginaryReserves.Sub(debtRes.Token0ImaginaryReserves, outDebt)
	}
}
func refToAdjustedAmount(amount *big.Int, decimals int64) *big.Int {
	diff := decimals - DexAmountsDecimals
	result := new(big.Int)

	switch {
	case diff == 0:
		return result.Set(amount)
	case diff > 0:
		return result.Div(amount, bignumber.TenPowInt(diff))
	default:
		return result.Mul(amount, bignumber.TenPowInt(-diff))
	}
}

func refFromAdjustedAmount(adjustedAmount *big.Int, decimals int64) *big.Int {
	diff := decimals - DexAmountsDecimals
	result := new(big.Int)

	switch {
	case diff == 0:
		return result.Set(adjustedAmount)
	case diff < 0:
		return result.Div(adjustedAmount, bignumber.TenPowInt(-diff))
	default:
		return result.Mul(adjustedAmount, bignumber.TenPowInt(diff))
	}
}

// refCalcAmountOut is the frozen pre-round-9 CalcAmountOut (chain path oracle).
func refCalcAmountOut(s *PoolSimulator, param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if s.deriveErr != nil {
		return nil, s.deriveErr
	}
	if s.IsSwapAndArbitragePaused {
		return nil, ErrSwapAndArbitragePaused
	}
	if param.TokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}
	swap0To1 := param.TokenAmountIn.Token == s.Info.Tokens[0]
	var tokenInDecimals, tokenOutDecimals uint8
	if swap0To1 {
		tokenInDecimals = s.Token0Decimals
		tokenOutDecimals = s.Token1Decimals
	} else {
		tokenOutDecimals = s.Token0Decimals
		tokenInDecimals = s.Token1Decimals
	}
	feeFactor, revenueCut := s.refFeeAndRevenueCut()
	collateralReserves, debtReserves, dexLimits := s.CollateralReserves, s.DebtReserves, s.DexLimits
	chainState := s.ChainState
	tokenAmountOut, err := refSwapInChain(swap0To1, param.TokenAmountIn.Amount, &collateralReserves, &debtReserves,
		&dexLimits, int64(tokenInDecimals), int64(tokenOutDecimals), s.CenterPrice, s.SyncTimestamp,
		feeFactor, revenueCut, &chainState, true)
	if err != nil {
		return nil, err
	}
	if err := s.refValidateAmountOut(swap0To1, tokenAmountOut); err != nil {
		return nil, err
	}
	fee := new(big.Int).Mul(param.TokenAmountIn.Amount, new(big.Int).Sub(SixDecimals, feeFactor))
	fee.Div(fee, SixDecimals)
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: param.TokenOut, Amount: tokenAmountOut},
		Fee:            &pool.TokenAmount{Token: param.TokenAmountIn.Token, Amount: fee},
		Gas:            defaultGas,
		SwapInfo: SwapInfo{
			HasNative:             s.HasNative,
			NewCollateralReserves: collateralReserves,
			NewDebtReserves:       debtReserves,
			NewDexLimits:          dexLimits,
			NewChainState:         chainState,
		},
	}, nil
}

// refUpdateBalance is the frozen pre-round-9 UpdateBalance.
func refUpdateBalance(s *PoolSimulator, params pool.UpdateBalanceParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	for i := range s.Info.Tokens {
		if s.Info.Tokens[i] == input.Token {
			s.Info.Reserves[i] = new(big.Int).Add(s.Info.Reserves[i], input.Amount)
		}
		if s.Info.Tokens[i] == output.Token {
			s.Info.Reserves[i] = new(big.Int).Sub(s.Info.Reserves[i], output.Amount)
		}
	}
	if swapInfo, ok := params.SwapInfo.(SwapInfo); ok {
		if swapInfo.NewChainState != nil {
			col, debt, err := swapInfo.NewChainState.refDeriveReserves(int64(s.Token0Decimals), int64(s.Token1Decimals))
			if err != nil {
				s.deriveErr = err
				return
			}
			s.CollateralReserves, s.DebtReserves = col, debt
			s.DexLimits = swapInfo.NewChainState.refLimits()
			s.ChainState = swapInfo.NewChainState
		} else {
			s.CollateralReserves = swapInfo.NewCollateralReserves
			s.DebtReserves = swapInfo.NewDebtReserves
			s.DexLimits = swapInfo.NewDexLimits
			s.ChainState = nil
		}
	}
}

func refGetExpandedLimit(syncTime int64, limit TokenLimit) *big.Int {
	currentTime := time.Now().Unix() // get current time in seconds
	elapsedTime := currentTime - syncTime

	expandedAmount := limit.Available

	if elapsedTime < 10 {
		// if almost no time has elapsed, return available amount
		return expandedAmount
	} else if elapsedTime >= limit.ExpandDuration.Int64() {
		// if duration has passed, return max amount
		return limit.ExpandsTo
	}

	expandedAmount = new(big.Int).Sub(limit.ExpandsTo, limit.Available)
	expandedAmount.Mul(expandedAmount, big.NewInt(elapsedTime))
	expandedAmount.Div(expandedAmount, limit.ExpandDuration)
	expandedAmount.Add(expandedAmount, limit.Available)
	return expandedAmount
}
