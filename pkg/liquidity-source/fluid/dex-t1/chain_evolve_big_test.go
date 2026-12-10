package dexT1

import (
	"math/big"
)

// Big.Int port of the Liquidity userModule operate path, kept as test support: the differential
// oracle (reference_test.go) and the unit tests exercise these against the production uint256 path
// (chain_evolve_fast.go). Production no longer calls them.

// decode64 decodes a BigMathMinified word (8-bit exponent, mantissa above) without the interest flag.
func decode64(packed *big.Int) *big.Int {
	exp := new(big.Int).And(packed, big.NewInt(0xff))
	mant := new(big.Int).Rsh(packed, 8)
	return mant.Lsh(mant, uint(exp.Uint64()))
}

// bigMathPack mirrors BigMathMinified.toBigNumber with an 8-bit exponent, returning the PACKED
// BigNumber ((coefficient << 8) | exponent) for storage in a packed word.
func bigMathPack(v *big.Int, coeffBits uint, up bool) *big.Int {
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

func setBits(w, keep, val *big.Int, shift uint) *big.Int {
	r := new(big.Int).And(w, keep)
	return r.Or(r, new(big.Int).Lsh(val, shift))
}

// userOpPaused ports _isUserSupplyOperationPaused / _isUserBorrowOperationPaused: pause mode = user
// word bits 254-255; 2 pauses every direction, 3 pauses supply/borrow (positive delta), 1 pauses
// withdraw/payback (negative delta).
func userOpPaused(word *big.Int, positive bool) bool {
	mode := wbits(word, 254, 2).Int64()
	if mode == 2 {
		return true
	}
	if positive {
		return mode == 3
	}
	return mode == 1
}

// calcExchangePrices ports LiquidityCalcs.calcExchangePrices. ceilBorrow selects the deployed
// Liquidity library variant (borrow increase rounded up); the pool's own view library rounds down.
func calcExchangePrices(config *big.Int, t0 int64, ceilBorrow bool) (supplyEx, borrowEx *big.Int) {
	supplyEx = wbits(config, 91, 64)
	borrowEx = wbits(config, 155, 64)
	rate := wbits(config, 0, 16)
	lastTs := wbits(config, 58, 33).Int64()
	dt := big.NewInt(t0 - lastTs)
	borrowRatio := wbits(config, 234, 15)
	if dt.Sign() == 0 || rate.Sign() == 0 || borrowRatio.Cmp(big.NewInt(1)) == 0 {
		return supplyEx, borrowEx
	}
	num := new(big.Int).Mul(new(big.Int).Mul(borrowEx, rate), dt)
	if ceilBorrow {
		num.Add(num, new(big.Int).Sub(spyTimes1e4, big.NewInt(1)))
	}
	borrowEx = new(big.Int).Add(borrowEx, num.Div(num, spyTimes1e4))

	supplyRatio := wbits(config, 219, 15)
	if supplyRatio.Cmp(big.NewInt(1)) == 0 {
		return supplyEx, borrowEx
	}
	util := wbits(config, 30, 14)
	var temp *big.Int
	if supplyRatio.Bit(0) == 1 {
		r := new(big.Int).Rsh(supplyRatio, 1)
		temp = new(big.Int).Div(bI1e31, r)
		temp = new(big.Int).Div(new(big.Int).Mul(util, new(big.Int).Add(bI1e27, temp)), bI1e4)
	} else {
		r := new(big.Int).Rsh(supplyRatio, 1)
		temp = new(big.Int).Mul(new(big.Int).Mul(bI1e27, util), new(big.Int).Add(bI1e4, r))
		temp.Div(temp, new(big.Int).Mul(bI1e4, bI1e4))
	}
	if borrowRatio.Bit(0) == 1 {
		r := new(big.Int).Rsh(borrowRatio, 1)
		borrowRatio = new(big.Int).Div(new(big.Int).Mul(r, bI1e27), new(big.Int).Add(bI1e4, r))
	} else {
		r := new(big.Int).Rsh(borrowRatio, 1)
		borrowRatio = new(big.Int).Sub(bI1e27,
			new(big.Int).Div(new(big.Int).Mul(r, bI1e27), new(big.Int).Add(bI1e4, r)))
	}
	temp = new(big.Int).Div(new(big.Int).Mul(new(big.Int).Mul(bI1e4, temp), borrowRatio), bI1e54)
	fee := wbits(config, 16, 14)
	temp = new(big.Int).Mul(new(big.Int).Mul(rate, temp), new(big.Int).Sub(bI1e4, fee))
	inc := new(big.Int).Mul(new(big.Int).Mul(supplyEx, temp), dt)
	supplyEx = new(big.Int).Add(supplyEx, inc.Div(inc, spyTimes1e12))
	return supplyEx, borrowEx
}

func withdrawLimitBefore(word, supply *big.Int, elapsed int64) *big.Int {
	prev := decode64(wbits(word, 65, 64))
	if prev.Sign() == 0 {
		return prev
	}
	expandPercent := wbits(word, 162, 14)
	maxW := new(big.Int).Div(new(big.Int).Mul(supply, expandPercent), bI1e4)
	dur := wbits(word, 176, 24)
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

func borrowLimitBefore(word, borrow *big.Int, elapsed int64) *big.Int {
	expandPercent := wbits(word, 162, 14)
	maxExp := new(big.Int).Div(new(big.Int).Mul(borrow, expandPercent), bI1e4)
	maxExpanded := new(big.Int).Add(borrow, maxExp)
	dur := wbits(word, 176, 24)
	cur := new(big.Int)
	if dur.Sign() != 0 {
		cur.Div(new(big.Int).Mul(maxExp, big.NewInt(elapsed)), dur)
	}
	cur.Add(cur, decode64(wbits(word, 65, 64)))
	if cur.Cmp(maxExpanded) > 0 {
		cur = maxExpanded
	}
	base := decode64(wbits(word, 200, 18))
	if cur.Cmp(base) < 0 {
		return base
	}
	max := decode64(wbits(word, 218, 18))
	if cur.Cmp(max) > 0 {
		return max
	}
	return cur
}

func withdrawLimitAfter(word, supply, before *big.Int) *big.Int {
	base := decode64(wbits(word, 200, 18))
	if supply.Cmp(base) < 0 {
		return new(big.Int)
	}
	expandPercent := wbits(word, 162, 14)
	minLimit := new(big.Int).Sub(supply, new(big.Int).Div(new(big.Int).Mul(supply, expandPercent), bI1e4))
	if minLimit.Cmp(before) > 0 {
		return minLimit
	}
	return before
}

func borrowLimitAfter(word, borrow, before *big.Int) *big.Int {
	expandPercent := wbits(word, 162, 14)
	limit := new(big.Int).Add(borrow, new(big.Int).Div(new(big.Int).Mul(borrow, expandPercent), bI1e4))
	base := decode64(wbits(word, 200, 18))
	if limit.Cmp(base) < 0 {
		return base
	}
	max := decode64(wbits(word, 218, 18))
	if limit.Cmp(max) > 0 {
		limit = max
	}
	if before.Cmp(limit) > 0 {
		return limit
	}
	return before
}

// evolveSupplyWord ports the storage-update part of userModule _supplyOrWithdraw (limits + decay).
func evolveSupplyWord(word, delta *big.Int, t0 int64) (*big.Int, error) {
	if word.Sign() == 0 {
		return nil, ErrUserNotDefined
	}
	if userOpPaused(word, delta.Sign() > 0) {
		return nil, ErrUserPaused
	}
	supply := decode64(wbits(word, 1, 64))
	decay := decode64(wbits(word, 218, 26))
	durCPs := wbits(word, 244, 10).Int64()
	lastTs := wbits(word, 129, 33).Int64()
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
	before := withdrawLimitBefore(word, supply, t0-lastTs)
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
	after := withdrawLimitAfter(word, supply, before)
	if after.Sign() == 0 {
		decay = new(big.Int)
		durCPs = 0
	} else if before.Cmp(after) != 0 {
		if delta.Sign() > 0 {
			if before.Sign() == 0 {
				before = decode64(wbits(word, 200, 18))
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
		decay = bigMathPack(decay, 18, false)
		if durCPs > 1000 {
			durCPs = 1000
		} else if durCPs == 0 {
			durCPs = 1
		}
	}
	packedSupply := bigMathPack(supply, 56, false)
	if packedSupply.Cmp(wbits(word, 1, 64)) == 0 {
		return nil, ErrOperateAmountInsufficient
	}
	packedLimit := bigMathPack(after, 56, false)
	r := new(big.Int).And(word, userSupplyKeepMask)
	r.Or(r, new(big.Int).Lsh(packedSupply, 1))
	r.Or(r, new(big.Int).Lsh(packedLimit, 65))
	r.Or(r, new(big.Int).Lsh(big.NewInt(t0), 129))
	r.Or(r, new(big.Int).Lsh(decay, 218))
	r.Or(r, new(big.Int).Lsh(big.NewInt(durCPs), 244))
	return r, nil
}

// evolveBorrowWord ports the storage-update part of userModule _borrowOrPayback.
func evolveBorrowWord(word, delta *big.Int, t0 int64) (*big.Int, error) {
	if word.Sign() == 0 {
		return nil, ErrUserNotDefined
	}
	if userOpPaused(word, delta.Sign() > 0) {
		return nil, ErrUserPaused
	}
	borrow := decode64(wbits(word, 1, 64))
	lastTs := wbits(word, 129, 33).Int64()
	before := borrowLimitBefore(word, borrow, t0-lastTs)
	borrow = new(big.Int).Add(borrow, delta)
	if borrow.Sign() < 0 {
		return nil, ErrPaybackExceedsDebt
	}
	if delta.Sign() > 0 && borrow.Cmp(before) > 0 {
		return nil, ErrInsufficientBorrowable
	}
	after := borrowLimitAfter(word, borrow, before)
	packedBorrow := bigMathPack(borrow, 56, true)
	if packedBorrow.Cmp(wbits(word, 1, 64)) == 0 {
		return nil, ErrOperateAmountInsufficient
	}
	packedLimit := bigMathPack(after, 56, false)
	r := new(big.Int).And(word, userBorrowKeepMask)
	r.Or(r, new(big.Int).Lsh(packedBorrow, 1))
	r.Or(r, new(big.Int).Lsh(packedLimit, 65))
	r.Or(r, new(big.Int).Lsh(big.NewInt(t0), 129))
	return r, nil
}

// evolveTotals updates the totalAmounts word with the raw deltas of one operate (supply first, then
// borrow). Only the field whose delta is non-zero is repacked (supply ROUND_DOWN, borrow ROUND_UP).
func evolveTotals(word, supplyDelta, borrowDelta *big.Int, supplyInterest, borrowInterest bool) (*big.Int, error) {
	r := new(big.Int).Set(word)
	update := func(shift uint, delta *big.Int, up bool) error {
		packed := wbits(r, shift, 64)
		existing := decode64(packed)
		// _checkMaxOperateAmountRatio (11017); the 10000x multiply is unchecked on-chain (wraps).
		lim := new(big.Int)
		if delta.Sign() < 0 {
			lim.Rsh(existing, 1)
		} else {
			lim.And(lim.Mul(existing, bI1e4), refMaxU256)
		}
		if mag := new(big.Int).Abs(delta); mag.Cmp(ref2Pow80) > 0 && mag.Cmp(lim) > 0 {
			return ErrOperateAmountRatioExcess
		}
		v := new(big.Int).Add(existing, delta)
		if v.Sign() < 0 {
			v = new(big.Int)
		}
		np := bigMathPack(v, 56, up)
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

// ratiosUtil ports the supplyRatio/borrowRatio/utilization computation of userModule operate.
func ratiosUtil(sRaw, sFree, bRaw, bFree, sEx, bEx *big.Int, ceilSupplyRatio bool) (util, sRatio, bRatio *big.Int) {
	sw := new(big.Int).Mul(sRaw, sEx)
	sf := new(big.Int).Mul(sFree, bI1e12)
	totalS := new(big.Int).Add(sf, sw)
	sRatio = new(big.Int)
	switch {
	case sw.Cmp(sf) > 0:
		sRatio.Lsh(new(big.Int).Div(new(big.Int).Mul(sf, bI1e4), sw), 1)
	case sw.Cmp(sf) < 0:
		num := new(big.Int).Mul(sw, bI1e4)
		if ceilSupplyRatio {
			num.Add(num, new(big.Int).Sub(sf, big.NewInt(1)))
		}
		sRatio.Or(new(big.Int).Lsh(new(big.Int).Div(num, sf), 1), big.NewInt(1))
	case totalS.Sign() > 0:
		sRatio.Lsh(bI1e4, 1)
	}
	bw := new(big.Int).Mul(bRaw, bEx)
	bf := new(big.Int).Mul(bFree, bI1e12)
	totalB := new(big.Int).Add(bf, bw)
	bRatio = new(big.Int)
	switch {
	case bw.Cmp(bf) > 0:
		bRatio.Lsh(new(big.Int).Div(new(big.Int).Mul(bf, bI1e4), bw), 1)
	case bw.Cmp(bf) < 0:
		bRatio.Or(new(big.Int).Lsh(new(big.Int).Div(new(big.Int).Mul(bw, bI1e4), bf), 1), big.NewInt(1))
	case totalB.Sign() > 0:
		bRatio.Lsh(bI1e4, 1)
	}
	util = new(big.Int)
	if totalS.Sign() > 0 {
		util.Div(new(big.Int).Mul(totalB, bI1e4), totalS)
	}
	return util, sRatio, bRatio
}

func absDiff(a, b *big.Int) *big.Int {
	d := new(big.Int).Sub(a, b)
	return d.Abs(d)
}

// maybeWriteConfig ports the config storage-write trigger and update.
func maybeWriteConfig(config *big.Int, t0 int64, util, sRatio, bRatio, sEx, bEx, threshold *big.Int) (*big.Int, bool) {
	lastTs := wbits(config, 58, 33).Int64()
	write := t0 > lastTs+forceWriteAfter
	if !write {
		write = absDiff(util, wbits(config, 30, 14)).Cmp(threshold) > 0
	}
	if !write {
		old := wbits(config, 219, 15)
		if old.Bit(0) == sRatio.Bit(0) {
			write = absDiff(new(big.Int).Rsh(old, 1), new(big.Int).Rsh(sRatio, 1)).Cmp(threshold) > 0
		} else {
			write = true
		}
	}
	if !write {
		old := wbits(config, 234, 15)
		if old.Bit(0) == bRatio.Bit(0) {
			write = absDiff(new(big.Int).Rsh(old, 1), new(big.Int).Rsh(bRatio, 1)).Cmp(threshold) > 0
		} else {
			write = true
		}
	}
	if !write {
		return config, false
	}
	rate := wbits(config, 0, 16)
	r := new(big.Int).And(config, configKeepMask)
	r.Or(r, rate)
	r.Or(r, new(big.Int).Lsh(util, 30))
	r.Or(r, new(big.Int).Lsh(big.NewInt(t0), 58))
	r.Or(r, new(big.Int).Lsh(sEx, 91))
	r.Or(r, new(big.Int).Lsh(bEx, 155))
	r.Or(r, new(big.Int).Lsh(sRatio, 219))
	r.Or(r, new(big.Int).Lsh(bRatio, 234))
	return r, true
}

type tokenTotals struct {
	sRaw, sFree, bRaw, bFree *big.Int
}

func decodeTotals(word *big.Int) tokenTotals {
	return tokenTotals{
		sRaw:  decode64(wbits(word, 0, 64)),
		sFree: decode64(wbits(word, 64, 64)),
		bRaw:  decode64(wbits(word, 128, 64)),
		bFree: decode64(new(big.Int).Rsh(word, 192)),
	}
}

func (cs *ChainState) operatePrices() (sEx0, bEx0, sEx1, bEx1 *big.Int) {
	ceil := !cs.OldModule
	sEx0, bEx0 = calcExchangePrices(cs.ConfigWord0, cs.Timestamp, ceil)
	sEx1, bEx1 = calcExchangePrices(cs.ConfigWord1, cs.Timestamp, ceil)
	return
}

// minOperateAmount ports userModule _minOperateAmount.
func minOperateAmount(config *big.Int) (*big.Int, error) {
	decimals := wbits(config, 44, 5).Int64()
	if decimals < 6 || decimals > 18 || decimals == 10 {
		return nil, ErrTokenDecimalsOutOfRange
	}
	if exp := wbits(config, 49, 5).Int64(); exp != 0 {
		return new(big.Int).Exp(big.NewInt(10), big.NewInt(exp), nil), nil
	}
	if decimals < 9 {
		return big.NewInt(1000), nil
	}
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(decimals-6), nil), nil
}
