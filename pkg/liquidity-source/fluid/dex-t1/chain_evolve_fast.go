package dexT1

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// uint256 port of the Liquidity userModule operate path (ChainState.evolve). The storage words are
// decoded once into stack fields and every revert, rounding and packed-word bit matches the chain.
// Products that the chain divides at full precision use big256.MulDiv*; pure uint256 add/mul that
// would overflow revert on-chain, so they are checked and surfaced as ErrReservesMathPanic. Negative
// time deltas (block timestamp before a stored last-update) cannot occur on chain and are rejected.

var (
	fu1e4        = toU256(bI1e4)
	fu1e12       = toU256(bI1e12)
	fu1e27       = toU256(bI1e27)
	fu1e31       = toU256(bI1e31)
	fu1e54       = toU256(bI1e54)
	fuSpy1e4     = toU256(spyTimes1e4)
	fuSpy1e12    = toU256(spyTimes1e12)
	fuOne        = uint256.NewInt(1)
	fu2Pow80     = toU256(new(big.Int).Lsh(big.NewInt(1), 80))
	fuSupplyKeep = toU256(userSupplyKeepMask)
	fuBorrowKeep = toU256(userBorrowKeepMask)
	fuConfigKeep = toU256(configKeepMask)
	fPow10       [32]uint256.Int
)

func init() {
	for i := range fPow10 {
		fPow10[i].SetFromBig(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(i)), nil))
	}
}

func toU256(b *big.Int) uint256.Int {
	var u uint256.Int
	u.SetFromBig(b)
	return u
}

// cowWord returns the evolved word as big.Int, reusing the original pointer when the value is
// unchanged so a quote that leaves a word intact (e.g. exchange prices at the same timestamp) does
// not allocate. ChainState fields are big.Int at the boundary; the math itself stays uint256.
func cowWord(orig *big.Int, v *uint256.Int) *big.Int {
	var o uint256.Int
	if orig != nil && !o.SetFromBig(orig) && o.Cmp(v) == 0 {
		return orig
	}
	return v.ToBig()
}

// fbits extracts n bits at shift (n <= 64).
func fbits(w *uint256.Int, shift, n uint) uint256.Int {
	var r, mask uint256.Int
	r.Rsh(w, shift)
	if n >= 64 {
		mask.SetUint64(^uint64(0))
	} else {
		mask.SetUint64(1<<n - 1)
	}
	r.And(&r, &mask)
	return r
}

func fbitsU(w *uint256.Int, shift, n uint) uint64 {
	r := fbits(w, shift, n)
	return r.Uint64()
}

// fdecode64 decodes a BigMathMinified packed field (8-bit exponent, mantissa above). A decoded value
// wider than 256 bits is not a valid chain word.
func fdecode64(packed *uint256.Int) (uint256.Int, bool) {
	var v, mant uint256.Int
	exp := uint(packed[0] & 0xff)
	mant.Rsh(packed, 8)
	if mant.BitLen()+int(exp) > 256 {
		return v, false
	}
	v.Lsh(&mant, exp)
	return v, true
}

// fpack mirrors bigMathPack: (coefficient << 8) | exponent, rounding up when asked.
func fpack(v *uint256.Int, coeffBits uint, up bool) uint256.Int {
	var r, e uint256.Int
	if v.IsZero() {
		return r
	}
	exp := uint(0)
	if bl := uint(v.BitLen()); bl > coeffBits {
		exp = bl - coeffBits
	}
	r.Rsh(v, exp)
	if up && exp > 0 {
		r.AddUint64(&r, 1)
		if uint(r.BitLen()) > coeffBits {
			r.SetUint64(1)
			r.Lsh(&r, coeffBits-1)
			exp++
		}
	}
	r.Lsh(&r, 8)
	e.SetUint64(uint64(exp))
	r.Or(&r, &e)
	return r
}

func fsubClamped(a, b *uint256.Int) uint256.Int {
	var r uint256.Int
	if a.Cmp(b) > 0 {
		r.Sub(a, b)
	}
	return r
}

func fabsDiff(a, b *uint256.Int) uint256.Int {
	var r uint256.Int
	if a.Cmp(b) >= 0 {
		r.Sub(a, b)
	} else {
		r.Sub(b, a)
	}
	return r
}

func fcmpAbsDiff(a, b, thr *uint256.Int) bool {
	d := fabsDiff(a, b)
	return d.Cmp(thr) > 0
}

// fPaused ports _isUserSupplyOperationPaused / _isUserBorrowOperationPaused: mode 2 pauses every
// direction, 3 pauses supply/borrow (positive delta), 1 pauses withdraw/payback (negative delta).
func fPaused(mode uint64, positive bool) bool {
	if mode == 2 {
		return true
	}
	if positive {
		return mode == 3
	}
	return mode == 1
}

// fastToken holds one token's storage words decoded once per quote.
type fastToken struct {
	cfgWord, totalsWord, sWord, bWord uint256.Int

	rate, fee, threshold, maxUtilLiq uint64
	cfgLastTs                        int64
	sEx, bEx                         uint256.Int
	sRatio, bRatio, util             uint64
	minOp                            uint256.Int
	decimalsBad                      bool

	supply, pSupply, wPrev, wBase, decay uint256.Int
	sInterest                            bool
	sLastTs                              int64
	durCPs                               int64
	wExpandPct, wDur                     uint64
	sPauseMode                           uint64

	borrow, pBorrow, bPrev, bBase, bMax uint256.Int
	bInterest                           bool
	bLastTs                             int64
	bExpandPct, bDur                    uint64
	bPauseMode                          uint64

	tSRaw, tSFree, tBRaw, tBFree uint256.Int
	pSRaw, pSFree, pBRaw, pBFree uint256.Int
	maxUtilDex                   uint256.Int
}

func decodeFastToken(cs *ChainState, idx int) (fastToken, bool) {
	var t fastToken
	var cfg, cfg2, totals, sw, bw, maxUtil *big.Int
	var sInt, bInt bool
	if idx == 0 {
		cfg, cfg2, totals, sw, bw, maxUtil = cs.ConfigWord0, cs.Configs2Word0, cs.TotalAmountsWord0,
			cs.UserSupplyWord0, cs.UserBorrowWord0, cs.MaxUtilDex0
		sInt, bInt = cs.Supply0Interest, cs.Borrow0Interest
	} else {
		cfg, cfg2, totals, sw, bw, maxUtil = cs.ConfigWord1, cs.Configs2Word1, cs.TotalAmountsWord1,
			cs.UserSupplyWord1, cs.UserBorrowWord1, cs.MaxUtilDex1
		sInt, bInt = cs.Supply1Interest, cs.Borrow1Interest
	}
	if cfg == nil || cfg2 == nil || totals == nil || sw == nil || bw == nil || maxUtil == nil {
		return t, false
	}
	if cfg.Sign() < 0 || cfg2.Sign() < 0 || totals.Sign() < 0 || sw.Sign() < 0 || bw.Sign() < 0 || maxUtil.Sign() < 0 ||
		t.cfgWord.SetFromBig(cfg) || t.totalsWord.SetFromBig(totals) || t.sWord.SetFromBig(sw) ||
		t.bWord.SetFromBig(bw) || t.maxUtilDex.SetFromBig(maxUtil) {
		return t, false
	}
	var c2 uint256.Int
	if c2.SetFromBig(cfg2) {
		return t, false
	}

	t.rate = fbitsU(&t.cfgWord, 0, 16)
	t.fee = fbitsU(&t.cfgWord, 16, 14)
	t.util = fbitsU(&t.cfgWord, 30, 14)
	t.cfgLastTs = int64(fbitsU(&t.cfgWord, 58, 33))
	t.sEx = fbits(&t.cfgWord, 91, 64)
	t.bEx = fbits(&t.cfgWord, 155, 64)
	t.sRatio = fbitsU(&t.cfgWord, 219, 15)
	t.bRatio = fbitsU(&t.cfgWord, 234, 15)
	decimals := fbitsU(&t.cfgWord, 44, 5)
	t.decimalsBad = decimals < 6 || decimals > 18 || decimals == 10
	if cs.OldModule {
		t.threshold = fbitsU(&t.cfgWord, 44, 14)
	} else {
		t.threshold = cs.StorageUpdateThreshold
		if t.threshold == 0 {
			t.threshold = 20
		}
		if !t.decimalsBad {
			if exp := fbitsU(&t.cfgWord, 49, 5); exp != 0 {
				t.minOp = fPow10[exp]
			} else if decimals < 9 {
				t.minOp.SetUint64(1000)
			} else {
				t.minOp = fPow10[decimals-6]
			}
		}
	}
	t.maxUtilLiq = 10000
	if fbitsU(&t.cfgWord, 249, 1) == 1 {
		t.maxUtilLiq = fbitsU(&c2, 0, 14)
	}

	var ok bool
	t.sInterest, t.bInterest = sInt, bInt
	t.sPauseMode = fbitsU(&t.sWord, 254, 2)
	t.bPauseMode = fbitsU(&t.bWord, 254, 2)
	t.pSupply = fbits(&t.sWord, 1, 64)
	if t.supply, ok = fdecode64(&t.pSupply); !ok {
		return t, false
	}
	t.sLastTs = int64(fbitsU(&t.sWord, 129, 33))
	t.wExpandPct = fbitsU(&t.sWord, 162, 14)
	t.wDur = fbitsU(&t.sWord, 176, 24)
	wp := fbits(&t.sWord, 65, 64)
	if t.wPrev, ok = fdecode64(&wp); !ok {
		return t, false
	}
	wb := fbits(&t.sWord, 200, 18)
	if t.wBase, ok = fdecode64(&wb); !ok {
		return t, false
	}
	dp := fbits(&t.sWord, 218, 26)
	if t.decay, ok = fdecode64(&dp); !ok {
		return t, false
	}
	t.durCPs = int64(fbitsU(&t.sWord, 244, 10))

	t.pBorrow = fbits(&t.bWord, 1, 64)
	if t.borrow, ok = fdecode64(&t.pBorrow); !ok {
		return t, false
	}
	t.bLastTs = int64(fbitsU(&t.bWord, 129, 33))
	t.bExpandPct = fbitsU(&t.bWord, 162, 14)
	t.bDur = fbitsU(&t.bWord, 176, 24)
	bp := fbits(&t.bWord, 65, 64)
	if t.bPrev, ok = fdecode64(&bp); !ok {
		return t, false
	}
	bb := fbits(&t.bWord, 200, 18)
	if t.bBase, ok = fdecode64(&bb); !ok {
		return t, false
	}
	bm := fbits(&t.bWord, 218, 18)
	if t.bMax, ok = fdecode64(&bm); !ok {
		return t, false
	}

	t.pSRaw = fbits(&t.totalsWord, 0, 64)
	t.pSFree = fbits(&t.totalsWord, 64, 64)
	t.pBRaw = fbits(&t.totalsWord, 128, 64)
	t.pBFree = fbits(&t.totalsWord, 192, 64)
	if t.tSRaw, ok = fdecode64(&t.pSRaw); !ok {
		return t, false
	}
	if t.tSFree, ok = fdecode64(&t.pSFree); !ok {
		return t, false
	}
	if t.tBRaw, ok = fdecode64(&t.pBRaw); !ok {
		return t, false
	}
	if t.tBFree, ok = fdecode64(&t.pBFree); !ok {
		return t, false
	}
	return t, true
}

// fExchangePrices mirrors calcExchangePrices on the decoded config fields. Every product fits 256
// bits: sEx/bEx are 64-bit, rate 16-bit, util 14-bit, ratios 15-bit and dt < 2^33, so the widest
// intermediate (sEx * temp * dt) is < 2^190. A negative dt cannot occur on chain.
func fExchangePrices(t *fastToken, t0 int64, ceilBorrow bool) (sEx, bEx uint256.Int, ok bool) {
	sEx, bEx = t.sEx, t.bEx
	dt := t0 - t.cfgLastTs
	if dt == 0 || t.rate == 0 || t.bRatio == 1 {
		return sEx, bEx, true
	}
	if dt < 0 {
		return sEx, bEx, false
	}
	var num, rate, dtv, tmp uint256.Int
	rate.SetUint64(t.rate)
	dtv.SetUint64(uint64(dt))
	num.Mul(&bEx, &rate)
	num.Mul(&num, &dtv)
	if ceilBorrow {
		tmp.Sub(&fuSpy1e4, fuOne)
		num.Add(&num, &tmp)
	}
	num.Div(&num, &fuSpy1e4)
	bEx.Add(&bEx, &num)
	if t.sRatio == 1 {
		return sEx, bEx, true
	}

	var util, r, sr, br uint256.Int
	util.SetUint64(t.util)
	sr.SetUint64(t.sRatio >> 1)
	if t.sRatio&1 == 1 {
		tmp.Div(&fu1e31, &sr)
		tmp.Add(&tmp, &fu1e27)
		tmp.Mul(&util, &tmp)
		tmp.Div(&tmp, &fu1e4)
	} else {
		tmp.Mul(&fu1e27, &util)
		r.SetUint64(t.sRatio >> 1)
		r.AddUint64(&r, 10000)
		tmp.Mul(&tmp, &r)
		var den uint256.Int
		den.Mul(&fu1e4, &fu1e4)
		tmp.Div(&tmp, &den)
	}
	br.SetUint64(t.bRatio >> 1)
	var brDen, brNum uint256.Int
	brDen.AddUint64(&br, 10000)
	brNum.Mul(&br, &fu1e27)
	brNum.Div(&brNum, &brDen)
	if t.bRatio&1 == 1 {
		br = brNum
	} else {
		br.Sub(&fu1e27, &brNum)
	}
	tmp.Mul(&fu1e4, &tmp)
	tmp.Mul(&tmp, &br)
	tmp.Div(&tmp, &fu1e54)
	var feeComp uint256.Int
	feeComp.SetUint64(10000 - t.fee)
	tmp.Mul(&rate, &tmp)
	tmp.Mul(&tmp, &feeComp)
	var inc uint256.Int
	inc.Mul(&sEx, &tmp)
	inc.Mul(&inc, &dtv)
	inc.Div(&inc, &fuSpy1e12)
	sEx.Add(&sEx, &inc)
	return sEx, bEx, true
}

// fWithdrawBefore mirrors withdrawLimitBefore on decoded fields. supply * expandPercent and
// maxW * elapsed are divided at full precision (big256); a zero duration leaves the limit at prev.
func fWithdrawBefore(t *fastToken, supply *uint256.Int, elapsed int64) (uint256.Int, bool) {
	var cur, pct, maxW uint256.Int
	if t.wPrev.IsZero() {
		return cur, true
	}
	if elapsed < 0 {
		return cur, false
	}
	pct.SetUint64(t.wExpandPct)
	big256.MulDivDown(&maxW, supply, &pct, &fu1e4)
	if t.wDur != 0 {
		var e, dur, tmp uint256.Int
		e.SetUint64(uint64(elapsed))
		dur.SetUint64(t.wDur)
		big256.MulDivDown(&tmp, &maxW, &e, &dur)
		cur = fsubClamped(&t.wPrev, &tmp)
	} else {
		cur = t.wPrev
	}
	if maxW.Cmp(supply) <= 0 {
		var minLimit uint256.Int
		minLimit.Sub(supply, &maxW)
		if minLimit.Cmp(&cur) > 0 {
			cur = minLimit
		}
	}
	return cur, true
}

// fWithdrawAfter mirrors withdrawLimitAfter.
func fWithdrawAfter(t *fastToken, supply, before *uint256.Int) uint256.Int {
	var r, pct, maxW uint256.Int
	if supply.Cmp(&t.wBase) < 0 {
		return r
	}
	pct.SetUint64(t.wExpandPct)
	big256.MulDivDown(&maxW, supply, &pct, &fu1e4)
	if maxW.Cmp(supply) <= 0 {
		var minLimit uint256.Int
		minLimit.Sub(supply, &maxW)
		if minLimit.Cmp(before) > 0 {
			return minLimit
		}
	}
	return *before
}

// fBorrowBefore mirrors borrowLimitBefore.
func fBorrowBefore(t *fastToken, borrow *uint256.Int, elapsed int64) (uint256.Int, bool) {
	var cur, pct, maxExp, maxExpanded uint256.Int
	if elapsed < 0 {
		return cur, false
	}
	pct.SetUint64(t.bExpandPct)
	big256.MulDivDown(&maxExp, borrow, &pct, &fu1e4)
	if _, o := maxExpanded.AddOverflow(borrow, &maxExp); o {
		return cur, false
	}
	if t.bDur != 0 {
		var tmp, e, dur uint256.Int
		e.SetUint64(uint64(elapsed))
		dur.SetUint64(t.bDur)
		big256.MulDivDown(&tmp, &maxExp, &e, &dur)
		cur = tmp
	}
	if _, o := cur.AddOverflow(&cur, &t.bPrev); o {
		return cur, false
	}
	if cur.Cmp(&maxExpanded) > 0 {
		cur = maxExpanded
	}
	if cur.Cmp(&t.bBase) < 0 {
		return t.bBase, true
	}
	if cur.Cmp(&t.bMax) > 0 {
		return t.bMax, true
	}
	return cur, true
}

// fBorrowAfter mirrors borrowLimitAfter.
func fBorrowAfter(t *fastToken, borrow, before *uint256.Int) (uint256.Int, bool) {
	var limit, maxExp, pct uint256.Int
	pct.SetUint64(t.bExpandPct)
	big256.MulDivDown(&maxExp, borrow, &pct, &fu1e4)
	if _, o := limit.AddOverflow(borrow, &maxExp); o {
		return limit, false
	}
	if limit.Cmp(&t.bBase) < 0 {
		limit = t.bBase
	}
	if limit.Cmp(&t.bMax) > 0 {
		limit = t.bMax
	}
	if before.Cmp(&limit) > 0 {
		return limit, true
	}
	return *before, true
}

// fSupplyWord mirrors evolveSupplyWord; delta is sign+magnitude. Returns the new packed word and
// the new decoded raw supply.
func fSupplyWord(t *fastToken, delta *uint256.Int, neg bool, t0 int64) (uint256.Int, uint256.Int, error) {
	var zero uint256.Int
	if t.sWord.IsZero() {
		return zero, zero, ErrUserNotDefined
	}
	if fPaused(t.sPauseMode, !neg) {
		return zero, zero, ErrUserPaused
	}
	supply := t.supply
	decay := t.decay
	durCPs := t.durCPs
	if !decay.IsZero() {
		decayedCPs := (t0*10)/36 - (t.sLastTs*10)/36
		if decayedCPs < 0 {
			return zero, zero, ErrReservesMathPanic
		}
		if decayedCPs < durCPs {
			var d, dc, cp uint256.Int
			dc.SetUint64(uint64(decayedCPs))
			cp.SetUint64(uint64(durCPs))
			big256.MulDivDown(&d, &decay, &dc, &cp)
			decay.Sub(&decay, &d)
			durCPs -= decayedCPs
		} else {
			decay.Clear()
			durCPs = 0
		}
	}
	before, ok := fWithdrawBefore(t, &supply, t0-t.sLastTs)
	if !ok {
		return zero, zero, ErrReservesMathPanic
	}
	if neg {
		if delta.Cmp(&supply) > 0 {
			return zero, zero, ErrInsufficientReserve
		}
		supply.Sub(&supply, delta)
	} else if _, o := supply.AddOverflow(&supply, delta); o {
		return zero, zero, ErrReservesMathPanic
	}
	checkDecayExpansion := false
	if neg {
		if supply.Cmp(&before) < 0 {
			return zero, zero, ErrInsufficientWithdrawable
		}
		if !decay.IsZero() {
			if delta.Cmp(&decay) > 0 {
				before = fsubClamped(&before, &decay)
				decay.Clear()
			} else {
				before = fsubClamped(&before, delta)
				decay.Sub(&decay, delta)
			}
			checkDecayExpansion = true
		}
	}
	after := fWithdrawAfter(t, &supply, &before)
	if after.IsZero() {
		decay.Clear()
		durCPs = 0
	} else if before.Cmp(&after) != 0 {
		if !neg {
			if before.IsZero() {
				before = t.wBase
			}
			if after.Cmp(&before) > 0 {
				var newDecay, num, den, a, b uint256.Int
				newDecay.Sub(&after, &before)
				a.SetUint64(uint64(durCPs))
				if _, o := a.MulOverflow(&a, &decay); o {
					return zero, zero, ErrReservesMathPanic
				}
				b.SetUint64(1000)
				if _, o := b.MulOverflow(&b, &newDecay); o {
					return zero, zero, ErrReservesMathPanic
				}
				if _, o := num.AddOverflow(&a, &b); o {
					return zero, zero, ErrReservesMathPanic
				}
				if _, o := den.AddOverflow(&decay, &newDecay); o {
					return zero, zero, ErrReservesMathPanic
				}
				if den.IsZero() {
					return zero, zero, ErrReservesMathPanic
				}
				num.Div(&num, &den)
				durCPs = int64(num.Uint64())
				if durCPs < 80 {
					durCPs = 80
				}
				if _, o := decay.AddOverflow(&decay, &newDecay); o {
					return zero, zero, ErrReservesMathPanic
				}
			} else {
				decay.Clear()
				durCPs = 0
			}
		} else if checkDecayExpansion && after.Cmp(&before) > 0 {
			var d uint256.Int
			d.Sub(&after, &before)
			if _, o := decay.AddOverflow(&decay, &d); o {
				return zero, zero, ErrReservesMathPanic
			}
		}
	}
	var ten uint256.Int
	ten.SetUint64(10)
	if decay.Cmp(&ten) < 0 {
		decay.Clear()
		durCPs = 0
	} else {
		decay = fpack(&decay, 18, false)
		if durCPs > 1000 {
			durCPs = 1000
		} else if durCPs == 0 {
			durCPs = 1
		}
	}
	packedSupply := fpack(&supply, 56, false)
	if packedSupply.Cmp(&t.pSupply) == 0 {
		return zero, zero, ErrOperateAmountInsufficient
	}
	packedLimit := fpack(&after, 56, false)
	r := t.sWord
	r.And(&r, &fuSupplyKeep)
	var tmp uint256.Int
	tmp.Lsh(&packedSupply, 1)
	r.Or(&r, &tmp)
	tmp.Lsh(&packedLimit, 65)
	r.Or(&r, &tmp)
	tmp.SetUint64(uint64(t0))
	tmp.Lsh(&tmp, 129)
	r.Or(&r, &tmp)
	tmp.Lsh(&decay, 218)
	r.Or(&r, &tmp)
	tmp.SetUint64(uint64(durCPs))
	tmp.Lsh(&tmp, 244)
	r.Or(&r, &tmp)
	raw, _ := fdecode64(&packedSupply)
	return r, raw, nil
}

// fBorrowWord mirrors evolveBorrowWord.
func fBorrowWord(t *fastToken, delta *uint256.Int, neg bool, t0 int64) (uint256.Int, uint256.Int, error) {
	var zero uint256.Int
	if t.bWord.IsZero() {
		return zero, zero, ErrUserNotDefined
	}
	if fPaused(t.bPauseMode, !neg) {
		return zero, zero, ErrUserPaused
	}
	borrow := t.borrow
	before, ok := fBorrowBefore(t, &borrow, t0-t.bLastTs)
	if !ok {
		return zero, zero, ErrReservesMathPanic
	}
	if neg {
		if delta.Cmp(&borrow) > 0 {
			return zero, zero, ErrPaybackExceedsDebt
		}
		borrow.Sub(&borrow, delta)
	} else if _, o := borrow.AddOverflow(&borrow, delta); o {
		return zero, zero, ErrReservesMathPanic
	}
	if !neg && borrow.Cmp(&before) > 0 {
		return zero, zero, ErrInsufficientBorrowable
	}
	after, ok := fBorrowAfter(t, &borrow, &before)
	if !ok {
		return zero, zero, ErrReservesMathPanic
	}
	packedBorrow := fpack(&borrow, 56, true)
	if packedBorrow.Cmp(&t.pBorrow) == 0 {
		return zero, zero, ErrOperateAmountInsufficient
	}
	packedLimit := fpack(&after, 56, false)
	r := t.bWord
	r.And(&r, &fuBorrowKeep)
	var tmp uint256.Int
	tmp.Lsh(&packedBorrow, 1)
	r.Or(&r, &tmp)
	tmp.Lsh(&packedLimit, 65)
	r.Or(&r, &tmp)
	tmp.SetUint64(uint64(t0))
	tmp.Lsh(&tmp, 129)
	r.Or(&r, &tmp)
	raw, _ := fdecode64(&packedBorrow)
	return r, raw, nil
}

type fTotals struct {
	sRaw, sFree, bRaw, bFree uint256.Int
}

// fTotalsWord mirrors evolveTotals: only non-zero-delta fields are repacked; a non-zero delta that
// leaves the packed sub-word unchanged reverts. Each delta first passes _checkMaxOperateAmountRatio
// (11017): above 2^80 raw AND above half the existing total (withdraw/payback) or 10,000x it
// (deposit/borrow). The 10,000x multiply is unchecked on-chain, so it wraps like uint256.Mul.
func fTotalsWord(t *fastToken, sDelta *uint256.Int, sNeg bool, bDelta *uint256.Int, bNeg bool) (uint256.Int, fTotals, error) {
	var zero uint256.Int
	nt := fTotals{sRaw: t.tSRaw, sFree: t.tSFree, bRaw: t.tBRaw, bFree: t.tBFree}
	r := t.totalsWord
	update := func(shift uint, packed, decoded, delta *uint256.Int, neg, up bool, out *uint256.Int) error {
		var lim, v uint256.Int
		if neg {
			lim.Rsh(decoded, 1)
		} else {
			lim.Mul(decoded, &fu1e4)
		}
		if delta.Cmp(&fu2Pow80) > 0 && delta.Cmp(&lim) > 0 {
			return ErrOperateAmountRatioExcess
		}
		if neg {
			v = fsubClamped(decoded, delta)
		} else if _, o := v.AddOverflow(decoded, delta); o {
			return ErrReservesMathPanic
		}
		np := fpack(&v, 56, up)
		if np.Cmp(packed) == 0 {
			return ErrOperateAmountInsufficient
		}
		var field uint256.Int
		field.SetUint64(^uint64(0))
		field.Lsh(&field, shift)
		field.Not(&field)
		r.And(&r, &field)
		np.Lsh(&np, shift)
		r.Or(&r, &np)
		*out = v
		return nil
	}
	if !sDelta.IsZero() {
		shift := uint(64)
		packed, decoded, out := &t.pSFree, &t.tSFree, &nt.sFree
		if t.sInterest {
			shift = 0
			packed, decoded, out = &t.pSRaw, &t.tSRaw, &nt.sRaw
		}
		if err := update(shift, packed, decoded, sDelta, sNeg, false, out); err != nil {
			return zero, nt, err
		}
	}
	if !bDelta.IsZero() {
		shift := uint(192)
		packed, decoded, out := &t.pBFree, &t.tBFree, &nt.bFree
		if t.bInterest {
			shift = 128
			packed, decoded, out = &t.pBRaw, &t.tBRaw, &nt.bRaw
		}
		if err := update(shift, packed, decoded, bDelta, bNeg, true, out); err != nil {
			return zero, nt, err
		}
	}
	return r, nt, nil
}

// fRatiosUtil mirrors ratiosUtil. The raw*price products are checked (the chain multiplies in
// uint256); the ratio/utilization divisions run at full precision via big256.
func fRatiosUtil(sRaw, sFree, bRaw, bFree, sEx, bEx *uint256.Int, ceilSupplyRatio bool) (util uint256.Int, sRatio, bRatio uint64, ok bool) {
	var sw, sf, totalS, bw, bf, totalB, num uint256.Int
	if _, o := sw.MulOverflow(sRaw, sEx); o {
		return util, 0, 0, false
	}
	if _, o := sf.MulOverflow(sFree, &fu1e12); o {
		return util, 0, 0, false
	}
	if _, o := totalS.AddOverflow(&sf, &sw); o {
		return util, 0, 0, false
	}
	switch {
	case sw.Cmp(&sf) > 0:
		big256.MulDivDown(&num, &sf, &fu1e4, &sw)
		sRatio = num.Uint64() << 1
	case sw.Cmp(&sf) < 0:
		big256.MulDivRounding(&num, &sw, &fu1e4, &sf, ceilSupplyRatio)
		sRatio = num.Uint64()<<1 | 1
	case !totalS.IsZero():
		sRatio = 20000
	}
	if _, o := bw.MulOverflow(bRaw, bEx); o {
		return util, 0, 0, false
	}
	if _, o := bf.MulOverflow(bFree, &fu1e12); o {
		return util, 0, 0, false
	}
	if _, o := totalB.AddOverflow(&bf, &bw); o {
		return util, 0, 0, false
	}
	switch {
	case bw.Cmp(&bf) > 0:
		big256.MulDivDown(&num, &bf, &fu1e4, &bw)
		bRatio = num.Uint64() << 1
	case bw.Cmp(&bf) < 0:
		big256.MulDivDown(&num, &bw, &fu1e4, &bf)
		bRatio = num.Uint64()<<1 | 1
	case !totalB.IsZero():
		bRatio = 20000
	}
	if !totalS.IsZero() {
		big256.MulDivDown(&util, &totalB, &fu1e4, &totalS)
	}
	return util, sRatio, bRatio, true
}

// fMaybeWriteConfig mirrors maybeWriteConfig.
func fMaybeWriteConfig(t *fastToken, t0 int64, util *uint256.Int, sRatio, bRatio uint64, sEx, bEx *uint256.Int) (uint256.Int, bool) {
	write := t0 > t.cfgLastTs+forceWriteAfter
	var thr, old uint256.Int
	thr.SetUint64(t.threshold)
	if !write {
		old.SetUint64(t.util)
		write = fcmpAbsDiff(util, &old, &thr)
	}
	if !write {
		if t.sRatio&1 == sRatio&1 {
			old.SetUint64(t.sRatio >> 1)
			var nr uint256.Int
			nr.SetUint64(sRatio >> 1)
			write = fcmpAbsDiff(&old, &nr, &thr)
		} else {
			write = true
		}
	}
	if !write {
		if t.bRatio&1 == bRatio&1 {
			old.SetUint64(t.bRatio >> 1)
			var nr uint256.Int
			nr.SetUint64(bRatio >> 1)
			write = fcmpAbsDiff(&old, &nr, &thr)
		} else {
			write = true
		}
	}
	if !write {
		return t.cfgWord, false
	}
	r := t.cfgWord
	r.And(&r, &fuConfigKeep)
	var tmp uint256.Int
	tmp.SetUint64(t.rate)
	r.Or(&r, &tmp)
	tmp.Lsh(util, 30)
	r.Or(&r, &tmp)
	tmp.SetUint64(uint64(t0))
	tmp.Lsh(&tmp, 58)
	r.Or(&r, &tmp)
	tmp.Lsh(sEx, 91)
	r.Or(&r, &tmp)
	tmp.Lsh(bEx, 155)
	r.Or(&r, &tmp)
	tmp.SetUint64(sRatio)
	tmp.Lsh(&tmp, 219)
	r.Or(&r, &tmp)
	tmp.SetUint64(bRatio)
	tmp.Lsh(&tmp, 234)
	r.Or(&r, &tmp)
	return r, true
}

// fFinish mirrors the finish closure of evolve: utilization revert, config write, view prices.
func fFinish(t *fastToken, nt fTotals, sEx, bEx *uint256.Int, borrowDelta *uint256.Int, borrowNeg bool, t0 int64, oldModule bool) (uint256.Int, uint256.Int, uint256.Int, error) {
	var zero uint256.Int
	util, sRatio, bRatio, ok := fRatiosUtil(&nt.sRaw, &nt.sFree, &nt.bRaw, &nt.bFree, sEx, bEx, !oldModule)
	if !ok {
		return zero, zero, zero, ErrReservesMathPanic
	}
	if !borrowNeg && !borrowDelta.IsZero() {
		var maxUtil uint256.Int
		maxUtil.SetUint64(t.maxUtilLiq)
		if util.Cmp(&maxUtil) > 0 {
			return zero, zero, zero, ErrInsufficientBorrowable
		}
	}
	if util.BitLen()+30 > 256 {
		return zero, zero, zero, ErrReservesMathPanic
	}
	newConfig, wrote := fMaybeWriteConfig(t, t0, &util, sRatio, bRatio, sEx, bEx)
	if wrote {
		return newConfig, *sEx, *bEx, nil
	}
	vs, vb, ok := fExchangePrices(t, t0, false)
	if !ok {
		return zero, zero, zero, ErrReservesMathPanic
	}
	return newConfig, vs, vb, nil
}

// fNativeToRaw converts a native amount to the raw position delta at full precision:
// amount * 1e12 / exchangePrice, rounded down for supply/payback and up for withdraw/borrow.
func fNativeToRaw(amount, ex *uint256.Int, roundUp bool) (uint256.Int, bool) {
	var r uint256.Int
	if ex.IsZero() {
		return r, false
	}
	big256.MulDivRounding(&r, amount, &fu1e12, ex, roundUp)
	return r, true
}

func (cs *ChainState) evolveFast(swap0To1 bool, amountIn, deposit, payback, outCol, outDebt *big.Int) (*ChainState, error) {
	var amtIn, dep, pay, oc, od uint256.Int
	if amountIn == nil || deposit == nil || payback == nil || outCol == nil || outDebt == nil ||
		amountIn.Sign() < 0 || deposit.Sign() < 0 || payback.Sign() < 0 || outCol.Sign() < 0 || outDebt.Sign() < 0 ||
		amtIn.SetFromBig(amountIn) || dep.SetFromBig(deposit) || pay.SetFromBig(payback) ||
		oc.SetFromBig(outCol) || od.SetFromBig(outDebt) {
		return nil, ErrReservesMathPanic
	}
	t0 := cs.Timestamp
	if t0 < 0 || t0 >= 1<<33 {
		return nil, ErrReservesMathPanic
	}
	inIdx, outIdx := 0, 1
	if !swap0To1 {
		inIdx, outIdx = 1, 0
	}
	tIn, ok := decodeFastToken(cs, inIdx)
	if !ok {
		return nil, ErrReservesMathPanic
	}
	tOut, ok := decodeFastToken(cs, outIdx)
	if !ok {
		return nil, ErrReservesMathPanic
	}
	return cs.evolveDecoded(&tIn, &tOut, swap0To1, &amtIn, &dep, &pay, &oc, &od)
}

// evolveDecoded runs the operate math on already-decoded tokens. It never writes to them.
func (cs *ChainState) evolveDecoded(tIn, tOut *fastToken, swap0To1 bool, amtIn, dep, pay, oc, od *uint256.Int) (*ChainState, error) {
	t0 := cs.Timestamp
	sExIn, bExIn, ok := fExchangePrices(tIn, t0, !cs.OldModule)
	if !ok {
		return nil, ErrReservesMathPanic
	}
	sExOut, bExOut, ok := fExchangePrices(tOut, t0, !cs.OldModule)
	if !ok {
		return nil, ErrReservesMathPanic
	}

	rawDelta := func(amt, ex *uint256.Int, interest, roundUp bool) (uint256.Int, bool) {
		if !interest {
			return *amt, true
		}
		return fNativeToRaw(amt, ex, roundUp)
	}
	supIn, ok := rawDelta(dep, &sExIn, tIn.sInterest, false)
	if !ok {
		return nil, ErrReservesMathPanic
	}
	payIn, ok := rawDelta(pay, &bExIn, tIn.bInterest, false)
	if !ok {
		return nil, ErrReservesMathPanic
	}
	wOut, ok := rawDelta(oc, &sExOut, tOut.sInterest, true)
	if !ok {
		return nil, ErrReservesMathPanic
	}
	bOut, ok := rawDelta(od, &bExOut, tOut.bInterest, true)
	if !ok {
		return nil, ErrReservesMathPanic
	}

	if !cs.OldModule {
		if tIn.decimalsBad {
			return nil, ErrTokenDecimalsOutOfRange
		}
		if (!dep.IsZero() && dep.Cmp(&tIn.minOp) < 0) || (!pay.IsZero() && pay.Cmp(&tIn.minOp) < 0) {
			return nil, ErrOperateAmountTooSmall
		}
		if tOut.decimalsBad {
			return nil, ErrTokenDecimalsOutOfRange
		}
		if (!oc.IsZero() && oc.Cmp(&tOut.minOp) < 0) || (!od.IsZero() && od.Cmp(&tOut.minOp) < 0) {
			return nil, ErrOperateAmountTooSmall
		}
	}

	newSIn, newSInRaw := tIn.sWord, tIn.supply
	if !supIn.IsZero() {
		var err error
		if newSIn, newSInRaw, err = fSupplyWord(tIn, &supIn, false, t0); err != nil {
			return nil, err
		}
	}
	newBIn, newBInRaw := tIn.bWord, tIn.borrow
	if !payIn.IsZero() {
		var err error
		if newBIn, newBInRaw, err = fBorrowWord(tIn, &payIn, true, t0); err != nil {
			return nil, err
		}
	}
	newSOut, newSOutRaw := tOut.sWord, tOut.supply
	if !wOut.IsZero() {
		var err error
		if newSOut, newSOutRaw, err = fSupplyWord(tOut, &wOut, true, t0); err != nil {
			return nil, err
		}
	}
	newBOut, newBOutRaw := tOut.bWord, tOut.borrow
	if !bOut.IsZero() {
		var err error
		if newBOut, newBOutRaw, err = fBorrowWord(tOut, &bOut, false, t0); err != nil {
			return nil, err
		}
	}
	newTotalsIn, ntIn, err := fTotalsWord(tIn, &supIn, false, &payIn, true)
	if err != nil {
		return nil, err
	}
	newTotalsOut, ntOut, err := fTotalsWord(tOut, &wOut, true, &bOut, false)
	if err != nil {
		return nil, err
	}
	cfgIn, vsIn, vbIn, err := fFinish(tIn, ntIn, &sExIn, &bExIn, &payIn, true, t0, cs.OldModule)
	if err != nil {
		return nil, err
	}
	cfgOut, vsOut, vbOut, err := fFinish(tOut, ntOut, &sExOut, &bExOut, &bOut, false, t0, cs.OldModule)
	if err != nil {
		return nil, err
	}

	var amountOut uint256.Int
	if _, o := amountOut.AddOverflow(oc, od); o {
		return nil, ErrReservesMathPanic
	}
	balanceIn, balanceOut := cs.LiquidityBalance0, cs.LiquidityBalance1
	if !swap0To1 {
		balanceIn, balanceOut = cs.LiquidityBalance1, cs.LiquidityBalance0
	}
	var newBalIn, newBalOut *big.Int
	if balanceOut != nil {
		var bo uint256.Int
		if balanceOut.Sign() < 0 || bo.SetFromBig(balanceOut) {
			return nil, ErrReservesMathPanic
		}
		if amountOut.Cmp(&bo) > 0 {
			return nil, ErrInsufficientLiquidityBalance
		}
		bo.Sub(&bo, &amountOut)
		newBalOut = bo.ToBig()
	}
	if tOut.maxUtilDex.Cmp(&fu1e4) < 0 {
		storedUtil := fbits(&cfgOut, 30, 14)
		if storedUtil.Cmp(&tOut.maxUtilDex) > 0 {
			return nil, ErrUtilizationCapReached
		}
	}
	if balanceIn != nil {
		var bi uint256.Int
		if balanceIn.Sign() < 0 || bi.SetFromBig(balanceIn) {
			return nil, ErrReservesMathPanic
		}
		if _, o := bi.AddOverflow(&bi, amtIn); o {
			return nil, ErrReservesMathPanic
		}
		newBalIn = bi.ToBig()
	}

	n := *cs
	if swap0To1 {
		n.LiquidityBalance0, n.LiquidityBalance1 = newBalIn, newBalOut
		n.UserSupplyWord0, n.UserBorrowWord0, n.TotalAmountsWord0, n.ConfigWord0 =
			cowWord(cs.UserSupplyWord0, &newSIn), cowWord(cs.UserBorrowWord0, &newBIn), cowWord(cs.TotalAmountsWord0, &newTotalsIn), cowWord(cs.ConfigWord0, &cfgIn)
		n.UserSupplyWord1, n.UserBorrowWord1, n.TotalAmountsWord1, n.ConfigWord1 =
			cowWord(cs.UserSupplyWord1, &newSOut), cowWord(cs.UserBorrowWord1, &newBOut), cowWord(cs.TotalAmountsWord1, &newTotalsOut), cowWord(cs.ConfigWord1, &cfgOut)
		n.SupplyExPrice0, n.BorrowExPrice0, n.SupplyExPrice1, n.BorrowExPrice1 =
			cowWord(cs.SupplyExPrice0, &vsIn), cowWord(cs.BorrowExPrice0, &vbIn), cowWord(cs.SupplyExPrice1, &vsOut), cowWord(cs.BorrowExPrice1, &vbOut)
		n.RawSupply0, n.RawBorrow0 = cowWord(cs.RawSupply0, &newSInRaw), cowWord(cs.RawBorrow0, &newBInRaw)
		n.RawSupply1, n.RawBorrow1 = cowWord(cs.RawSupply1, &newSOutRaw), cowWord(cs.RawBorrow1, &newBOutRaw)
	} else {
		n.LiquidityBalance1, n.LiquidityBalance0 = newBalIn, newBalOut
		n.UserSupplyWord1, n.UserBorrowWord1, n.TotalAmountsWord1, n.ConfigWord1 =
			cowWord(cs.UserSupplyWord1, &newSIn), cowWord(cs.UserBorrowWord1, &newBIn), cowWord(cs.TotalAmountsWord1, &newTotalsIn), cowWord(cs.ConfigWord1, &cfgIn)
		n.UserSupplyWord0, n.UserBorrowWord0, n.TotalAmountsWord0, n.ConfigWord0 =
			cowWord(cs.UserSupplyWord0, &newSOut), cowWord(cs.UserBorrowWord0, &newBOut), cowWord(cs.TotalAmountsWord0, &newTotalsOut), cowWord(cs.ConfigWord0, &cfgOut)
		n.SupplyExPrice1, n.BorrowExPrice1, n.SupplyExPrice0, n.BorrowExPrice0 =
			cowWord(cs.SupplyExPrice1, &vsIn), cowWord(cs.BorrowExPrice1, &vbIn), cowWord(cs.SupplyExPrice0, &vsOut), cowWord(cs.BorrowExPrice0, &vbOut)
		n.RawSupply1, n.RawBorrow1 = cowWord(cs.RawSupply1, &newSInRaw), cowWord(cs.RawBorrow1, &newBInRaw)
		n.RawSupply0, n.RawBorrow0 = cowWord(cs.RawSupply0, &newSOutRaw), cowWord(cs.RawBorrow0, &newBOutRaw)
	}
	return &n, nil
}

// chainView caches the decoded storage words of one ChainState snapshot. Built only in
// NewPoolSimulator / UpdateBalance (never inside a quote, which must stay pure). matches
// re-checks every input the decode depends on, so an in-place mutation or a replaced snapshot
// falls back to a fresh stack decode instead of using stale fields.
type chainView struct {
	cs                               *ChainState
	t0, t1                           fastToken
	ts                               int64
	old                              bool
	s0, s1, b0, b1                   bool
	us0, us1, ub0, ub1               *big.Int
	cfg0, cfg1, tot0, tot1, c20, c21 *big.Int
	mu0, mu1                         *big.Int
}

func buildChainView(cs *ChainState) *chainView {
	if cs == nil {
		return nil
	}
	t0, ok0 := decodeFastToken(cs, 0)
	t1, ok1 := decodeFastToken(cs, 1)
	if !ok0 || !ok1 {
		return nil
	}
	return &chainView{
		cs: cs, t0: t0, t1: t1, ts: cs.Timestamp, old: cs.OldModule,
		s0: cs.Supply0Interest, s1: cs.Supply1Interest, b0: cs.Borrow0Interest, b1: cs.Borrow1Interest,
		us0: cs.UserSupplyWord0, us1: cs.UserSupplyWord1, ub0: cs.UserBorrowWord0, ub1: cs.UserBorrowWord1,
		cfg0: cs.ConfigWord0, cfg1: cs.ConfigWord1, tot0: cs.TotalAmountsWord0, tot1: cs.TotalAmountsWord1,
		c20: cs.Configs2Word0, c21: cs.Configs2Word1, mu0: cs.MaxUtilDex0, mu1: cs.MaxUtilDex1,
	}
}

func (v *chainView) matches(cs *ChainState) bool {
	return v != nil && v.cs == cs && cs.Timestamp == v.ts && cs.OldModule == v.old &&
		cs.Supply0Interest == v.s0 && cs.Supply1Interest == v.s1 &&
		cs.Borrow0Interest == v.b0 && cs.Borrow1Interest == v.b1 &&
		cs.UserSupplyWord0 == v.us0 && cs.UserSupplyWord1 == v.us1 &&
		cs.UserBorrowWord0 == v.ub0 && cs.UserBorrowWord1 == v.ub1 &&
		cs.ConfigWord0 == v.cfg0 && cs.ConfigWord1 == v.cfg1 &&
		cs.TotalAmountsWord0 == v.tot0 && cs.TotalAmountsWord1 == v.tot1 &&
		cs.Configs2Word0 == v.c20 && cs.Configs2Word1 == v.c21 &&
		cs.MaxUtilDex0 == v.mu0 && cs.MaxUtilDex1 == v.mu1
}

// evolveWithView uses the cached decode when it still describes cs, else the per-quote decode.
func (cs *ChainState) evolveWithView(v *chainView, swap0To1 bool, amountIn, deposit, payback, outCol, outDebt *big.Int) (*ChainState, error) {
	if v.matches(cs) {
		var amtIn, dep, pay, oc, od uint256.Int
		if amountIn != nil && deposit != nil && payback != nil && outCol != nil && outDebt != nil &&
			amountIn.Sign() >= 0 && deposit.Sign() >= 0 && payback.Sign() >= 0 && outCol.Sign() >= 0 && outDebt.Sign() >= 0 &&
			!amtIn.SetFromBig(amountIn) && !dep.SetFromBig(deposit) && !pay.SetFromBig(payback) &&
			!oc.SetFromBig(outCol) && !od.SetFromBig(outDebt) && cs.Timestamp >= 0 && cs.Timestamp < 1<<33 {
			tIn, tOut := &v.t0, &v.t1
			if !swap0To1 {
				tIn, tOut = tOut, tIn
			}
			return cs.evolveDecoded(tIn, tOut, swap0To1, &amtIn, &dep, &pay, &oc, &od)
		}
	}
	return cs.evolveFast(swap0To1, amountIn, deposit, payback, outCol, outDebt)
}
