package spireprop

import (
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	uOne         = uint256.NewInt(1)
	uQ96         = new(uint256.Int).Lsh(uOne, 96)
	uFeeScale    = uint256.NewInt(feeDenominator)
	uOffsetScale = uint256.NewInt(1_000_000_000)
	uMaxUint128  = new(uint256.Int).Sub(new(uint256.Int).Lsh(uOne, 128), uOne)
	uMaxUint256  = new(uint256.Int).SetAllOne()

	u7           = uint256.NewInt(7)
	iMaxPosition = new(uint256.Int).Lsh(uOne, 126)
	iMinPosition = new(uint256.Int).Neg(iMaxPosition)
	i128Limit    = new(uint256.Int).Lsh(uOne, 127)
	iMinInt128   = new(uint256.Int).Neg(i128Limit)
)

type QuoteWord struct {
	BlockStamp  uint32
	SqrtOffset  int16
	AskFeePips  uint16
	BidFeePips  uint16
	L1Float     uint16
	L2Float     uint16
	KinkFloat   uint16
	CliffBlocks uint16
	AckCumLots  int64
	RefEpoch    uint8
	Flags       uint8
	Reserved    uint32
}

func DecodeFloat16(f uint16) (uint256.Int, error) {
	var z uint256.Int
	if f == 0 {
		return z, nil
	}
	exp := uint(f >> 9)
	if exp > 118 {
		return z, ErrInvalidFloat
	}
	z.SetUint64(uint64((f & 0x1ff) | 0x200))
	z.Lsh(&z, exp)
	return z, nil
}

func UnpackWord(word *uint256.Int) QuoteWord {
	return QuoteWord{
		BlockStamp:  uint32(word[3] >> 32),
		SqrtOffset:  int16(word[3] >> 16),
		AskFeePips:  uint16(word[3]),
		BidFeePips:  uint16(word[2] >> 48),
		L1Float:     uint16(word[2] >> 32),
		L2Float:     uint16(word[2] >> 16),
		KinkFloat:   uint16(word[2]),
		CliffBlocks: uint16(word[1] >> 48),
		AckCumLots:  int64(word[1]<<16 | word[0]>>48),
		RefEpoch:    uint8(word[0] >> 40),
		Flags:       uint8(word[0] >> 32),
		Reserved:    uint32(word[0]),
	}
}

// NetAtomsFromAck mirrors PropVaultMath.netAtomsFromAck with the EVM's signed ops:
// netLots = signextend(7, sdiv(c, l) - signextend(7, ack)); net = netLots*l + smod(c, l).
func NetAtomsFromAck(cumAtoms *uint256.Int, ackCumLots int64, lot *uint256.Int) uint256.Int {
	var q, ack, net, r uint256.Int
	q.SDiv(cumAtoms, lot)
	ack.SetUint64(uint64(ackCumLots))
	ack.ExtendSign(&ack, u7)
	q.Sub(&q, &ack)
	q.ExtendSign(&q, u7)
	// |netLots| < 2^63 and lot < 2^96, so the product cannot wrap.
	net.Mul(&q, lot)
	return *net.Add(&net, r.SMod(cumAtoms, lot))
}

func mulDivDownOverflow(res, a, b, d *uint256.Int) bool {
	if d.IsZero() {
		return true
	}
	_, ov := res.MulDivOverflow(a, b, d)
	return ov
}

func mulDivUpOverflow(res, a, b, d *uint256.Int) bool {
	if d.IsZero() {
		return true
	}
	return v3Utils.MulDivRoundingUpV2(a, b, d, res) != nil
}

// mulDivFee mirrors Solidity's checked `amount * factor / 1e6`: overflow of the
// 256-bit product reverts on chain, so it is an error here.
func mulDivFee(amount *uint256.Int, factor uint64) (res uint256.Int, err error) {
	var f uint256.Int
	if _, ov := res.MulOverflow(amount, f.SetUint64(factor)); ov {
		return res, ErrOverflow
	}
	return *res.Div(&res, uFeeScale), nil
}

func keep(amount *uint256.Int, fee uint32) (uint256.Int, error) {
	return mulDivFee(amount, uint64(feeDenominator-fee))
}

func protocolFee(amount *uint256.Int, fee uint16) (uint256.Int, error) {
	return mulDivFee(amount, uint64(fee))
}

func uMin(a, b uint256.Int) uint256.Int {
	if a.Cmp(&b) <= 0 {
		return a
	}
	return b
}

func uMax(a, b uint256.Int) uint256.Int {
	if a.Cmp(&b) >= 0 {
		return a
	}
	return b
}

// Positions are two's-complement int256 values held in uint256.Int, compared with S* ops.
func iMin(a, b uint256.Int) uint256.Int {
	if b.Slt(&a) {
		return b
	}
	return a
}

func iMax(a, b uint256.Int) uint256.Int {
	if a.Slt(&b) {
		return b
	}
	return a
}

func i256SubToU256(hi, lo *uint256.Int) uint256.Int {
	var d uint256.Int
	return *d.Sub(hi, lo)
}

type anchor struct {
	position  uint256.Int
	sqrt      uint256.Int
	liquidity uint256.Int
	n         uint256.Int
}

func newAnchor(position uint256.Int, sqrt, liquidity uint256.Int) anchor {
	var n uint256.Int
	n.Lsh(&liquidity, 96)
	return anchor{position: position, sqrt: sqrt, liquidity: liquidity, n: n}
}

// CurveV2 is immutable after construction and can be shared between snapshots.
type CurveV2 struct {
	anchors            [3]anchor
	minSqrt, maxSqrt   uint256.Int
	minPrice, maxPrice uint256.Int
	posMin, posMax     uint256.Int
}

func NewCurveV2(refSqrt *uint256.Int, bandPpm, stepPpb uint32, word QuoteWord) (*CurveV2, error) {
	l1, err := DecodeFloat16(word.L1Float)
	if err != nil {
		return nil, err
	}
	if l1.IsZero() {
		return nil, ErrNoQuote
	}
	l2, err := DecodeFloat16(word.L2Float)
	if err != nil {
		return nil, err
	}
	kink, err := DecodeFloat16(word.KinkFloat)
	if err != nil {
		return nil, err
	}
	if refSqrt == nil || refSqrt.BitLen() > 128 || bandPpm >= feeDenominator || l2.IsZero() || l2.Gt(&l1) {
		return nil, ErrInvalidQuote
	}

	var offsetFactor, center uint256.Int
	offsetFactor.SetUint64(uint64(1_000_000_000 + int64(word.SqrtOffset)*int64(stepPpb)))
	big256.MulDivDown(&center, refSqrt, &offsetFactor, uOffsetScale)
	if center.IsZero() || center.BitLen() > 128 {
		return nil, ErrInvalidQuote
	}
	inner := newAnchor(uint256.Int{}, center, l1)

	var kinkCenter, twiceKinkCenter uint256.Int
	if _, ov := kinkCenter.MulOverflow(&kink, &center); ov || kinkCenter.BitLen() > 255 {
		return nil, ErrInvalidQuote
	}
	twiceKinkCenter.Lsh(&kinkCenter, 1)
	if twiceKinkCenter.Gt(&inner.n) {
		return nil, ErrInvalidQuote
	}

	var denLo, denHi, sqrtLo, sqrtHi uint256.Int
	denLo.Add(&inner.n, &kinkCenter)
	denHi.Sub(&inner.n, &kinkCenter)
	big256.MulDivDown(&sqrtLo, &inner.n, &center, &denLo)
	big256.MulDivDown(&sqrtHi, &inner.n, &center, &denHi)

	var loBand, hiBand, minSqrt, maxSqrt, minPrice, maxPrice uint256.Int
	loBand.SetUint64(uint64(feeDenominator - bandPpm))
	hiBand.SetUint64(uint64(feeDenominator + bandPpm))
	big256.MulDivDown(&minSqrt, refSqrt, &loBand, uFeeScale)
	big256.MulDivDown(&maxSqrt, refSqrt, &hiBand, uFeeScale)
	if minSqrt.IsZero() || !minSqrt.Lt(&maxSqrt) || maxSqrt.BitLen() > 128 {
		return nil, ErrInvalidQuote
	}
	// pMinQ96 = (refMin * refMin) >> 96 uses a checked multiply on chain.
	if _, ov := minPrice.MulOverflow(&minSqrt, &minSqrt); ov {
		return nil, ErrInvalidQuote
	}
	minPrice.Rsh(&minPrice, 96)
	big256.MulDivUp(&maxPrice, &maxSqrt, &maxSqrt, uQ96)
	if minPrice.IsZero() {
		return nil, ErrInvalidQuote // the chain panics dividing by it in buys
	}

	var kinkPos, negKinkPos uint256.Int
	kinkPos = uint256.Int(kink) // kink < 2^128
	negKinkPos.Neg(&kinkPos)

	c := &CurveV2{
		anchors:  [3]anchor{newAnchor(negKinkPos, sqrtLo, l2), inner, newAnchor(kinkPos, sqrtHi, l2)},
		minSqrt:  minSqrt,
		maxSqrt:  maxSqrt,
		minPrice: minPrice,
		maxPrice: maxPrice,
	}
	var err2 error
	if c.posMin, c.posMax, err2 = c.domainBounds(); err2 != nil {
		return nil, ErrInvalidQuote
	}
	return c, nil
}

// Price returns the exact floored sqrt price, or ErrOutOfBand if the
// coordinate would make the Solidity denominator invalid.
func (c *CurveV2) Price(pos *uint256.Int) (uint256.Int, error) {
	side := 0
	if pos.Sgt(&c.anchors[2].position) {
		side = 1
	} else if pos.Slt(&c.anchors[0].position) {
		side = -1
	}
	a := &c.anchors[side+1]
	var delta uint256.Int
	delta.Sub(pos, &a.position)

	var absDelta, prod, den, out uint256.Int
	if delta.Sign() >= 0 {
		absDelta = uint256.Int(delta)
		if _, ov := prod.MulOverflow(&absDelta, &a.sqrt); ov || !prod.Lt(&a.n) {
			return out, ErrOutOfBand
		}
		den.Sub(&a.n, &prod)
	} else {
		var neg uint256.Int
		neg.Neg(&delta)
		absDelta = uint256.Int(neg)
		if _, ov := prod.MulOverflow(&absDelta, &a.sqrt); ov {
			return out, ErrOutOfBand
		}
		if _, ov := den.AddOverflow(&a.n, &prod); ov {
			return out, ErrOutOfBand
		}
	}
	if mulDivDownOverflow(&out, &a.n, &a.sqrt, &den) {
		return out, ErrOutOfBand
	}
	return out, nil
}

// floorDivI floors num/d for a positive d, as the chain's `f = num / d; if (num < 0 && num % d != 0) --f`.
func floorDivI(num, d *uint256.Int) uint256.Int {
	var q, r uint256.Int
	q.SDiv(num, d)
	if num.Sign() < 0 && !r.SMod(num, d).IsZero() {
		q.Sub(&q, uOne)
	}
	return q
}

// lastLe mirrors PropVaultMath._lastLe: the last position on one segment whose
// price is <= limit. Every revert condition on-chain is an error here.
func lastLe(o *uint256.Int, p, n, limit *uint256.Int) (uint256.Int, error) {
	var limitPlus1, q, nm1 uint256.Int
	var num, d, out uint256.Int
	if _, ov := limitPlus1.AddOverflow(limit, uOne); ov || mulDivDownOverflow(&q, n, p, &limitPlus1) || q.BitLen() > 255 {
		return out, ErrOverflow
	}
	nm1.SubUint64(n, 1)
	num = uint256.Int(nm1) // n = l << 96 < 2^224
	num.Sub(&num, (*uint256.Int)(&q))
	d = uint256.Int(*p) // p < 2^128
	f := floorDivI(&num, &d)
	return *out.Add(o, &f), nil
}

// firstGe mirrors PropVaultMath._firstGe: the first position on one segment
// whose price is >= limit.
func firstGe(o *uint256.Int, p, n, limit *uint256.Int) (uint256.Int, error) {
	var q uint256.Int
	var neg, d, out uint256.Int
	if mulDivDownOverflow(&q, n, p, limit) || q.BitLen() > 255 {
		return out, ErrOverflow
	}
	neg = uint256.Int(q)
	nI := uint256.Int(*n)
	neg.Sub(&neg, &nI)
	d = uint256.Int(*p)
	f := floorDivI(&neg, &d)
	return *out.Sub(o, &f), nil
}

// LastLe inverts floor(N*p / (N - (pos-o)*p)) <= limit on side -1, 0 or 1.
func (c *CurveV2) LastLe(side int, limit *uint256.Int) (uint256.Int, error) {
	a := &c.anchors[side+1]
	return lastLe(&a.position, &a.sqrt, &a.n, limit)
}

// FirstGe inverts floor(N*p / (N - (pos-o)*p)) >= limit on side -1, 0 or 1.
func (c *CurveV2) FirstGe(side int, limit *uint256.Int) (uint256.Int, error) {
	a := &c.anchors[side+1]
	return firstGe(&a.position, &a.sqrt, &a.n, limit)
}

func (c *CurveV2) domainBounds() (posMin, posMax uint256.Int, err error) {
	lo, hi := &c.anchors[0], &c.anchors[2]
	var v uint256.Int
	switch {
	case c.maxSqrt.Lt(&lo.sqrt):
		if v, err = c.LastLe(-1, &c.maxSqrt); err == nil {
			posMax = iMin(lo.position, v)
		}
	case c.maxSqrt.Lt(&hi.sqrt):
		if v, err = c.LastLe(0, &c.maxSqrt); err == nil {
			posMax = iMin(hi.position, iMax(lo.position, v))
		}
	default:
		if v, err = c.LastLe(1, &c.maxSqrt); err == nil {
			posMax = iMax(hi.position, v)
		}
	}
	if err != nil {
		return
	}
	switch {
	case c.minSqrt.Gt(&hi.sqrt):
		if v, err = c.FirstGe(1, &c.minSqrt); err == nil {
			posMin = iMax(hi.position, v)
		}
	case c.minSqrt.Gt(&lo.sqrt):
		if v, err = c.FirstGe(0, &c.minSqrt); err == nil {
			posMin = iMax(lo.position, iMin(hi.position, v))
		}
	default:
		if v, err = c.FirstGe(-1, &c.minSqrt); err == nil {
			posMin = iMin(lo.position, v)
		}
	}
	return iMax(posMin, *iMinPosition), iMin(posMax, *iMaxPosition), err
}

func (c *CurveV2) DomainBounds() (uint256.Int, uint256.Int) {
	return c.posMin, c.posMax
}

type span struct {
	side   int
	lo, hi uint256.Int
}

func (c *CurveV2) spans(left, right *uint256.Int) [3]span {
	lo, hi := c.anchors[0].position, c.anchors[2].position
	return [3]span{
		{-1, *left, iMin(*right, lo)},
		{0, iMax(*left, lo), iMin(*right, hi)},
		{1, iMax(*left, hi), *right},
	}
}

func (c *CurveV2) segmentValue(s span, buy bool) (value, sqrtLo uint256.Int, err error) {
	l := &c.anchors[s.side+1].liquidity
	lo, err := c.Price(&s.lo)
	if err != nil {
		return value, sqrtLo, err
	}
	hi, err := c.Price(&s.hi)
	if err != nil {
		return value, sqrtLo, err
	}
	var diff uint256.Int
	diff.Sub(&hi, &lo)
	// The chain computes (l * diff) >> 96 with a checked multiply.
	if _, ov := value.MulOverflow(l, &diff); ov {
		return value, sqrtLo, ErrOverflow
	}
	value.Rsh(&value, 96)
	if buy {
		if _, ov := value.AddOverflow(&value, uOne); ov {
			return value, sqrtLo, ErrOverflow
		}
	}
	return value, lo, nil
}

func (c *CurveV2) spanValue(left, right *uint256.Int, buy bool) (uint256.Int, error) {
	var total uint256.Int
	for _, s := range c.spans(left, right) {
		if !s.lo.Slt(&s.hi) {
			continue
		}
		value, _, err := c.segmentValue(s, buy)
		if err != nil {
			return total, err
		}
		if _, ov := total.AddOverflow(&total, &value); ov {
			return total, ErrOverflow
		}
	}
	return total, nil
}

func (c *CurveV2) buyCost(start, end *uint256.Int) (uint256.Int, error) {
	value, err := c.spanValue(start, end, true)
	if err != nil {
		return value, err
	}
	span := i256SubToU256(end, start)
	var collarCost uint256.Int
	if mulDivUpOverflow(&collarCost, &span, &c.minPrice, uQ96) {
		return value, ErrOverflow
	}
	return uMax(value, collarCost), nil
}

type Trade struct {
	Out, TotalFee, ProtoFee uint256.Int
	EndNet                  uint256.Int
}

func (c *CurveV2) validateTrade(start *uint256.Int, amount *uint256.Int, fee uint32, proto uint16) error {
	if start == nil || start.Slt(&c.posMin) || start.Sgt(&c.posMax) {
		return ErrOutOfBand
	}
	// The reference math also accepts zero input; swap entry points reject it.
	if amount == nil || amount.BitLen() > 128 {
		return ErrInvalidAmount
	}
	if fee >= maxTotalFeePips || uint32(proto) > fee {
		return ErrFee
	}
	return nil
}

func (c *CurveV2) SellBase(start *uint256.Int, baseIn *uint256.Int, fee uint32, proto uint16) (Trade, error) {
	if err := c.validateTrade(start, baseIn, fee, proto); err != nil {
		return Trade{}, err
	}
	var baseInI, end uint256.Int
	baseInI = uint256.Int(*baseIn) // baseIn < 2^128
	end.Sub(start, &baseInI)
	if end.Slt(&c.posMin) {
		return Trade{}, ErrOutOfBand
	}
	value, err := c.spanValue(&end, start, false)
	if err != nil {
		return Trade{}, err
	}
	// sellGrossCollared: min(curve value, mulDiv(baseIn, pMaxQ96, Q)); the chain's full-precision
	// mulDiv reverts only when its result exceeds 256 bits.
	var collarGross uint256.Int
	gross := value
	if mulDivDownOverflow(&collarGross, baseIn, &c.maxPrice, uQ96) {
		return Trade{}, ErrOverflow
	}
	if collarGross.Lt(&gross) {
		gross = collarGross
	}
	out, err := keep(&gross, fee)
	if err != nil {
		return Trade{}, err
	}
	pf, err := protocolFee(&gross, proto)
	if err != nil {
		return Trade{}, err
	}
	var totalFee uint256.Int
	totalFee.Sub(&gross, &out)
	return Trade{Out: out, TotalFee: totalFee, ProtoFee: pf, EndNet: end}, nil
}

func (c *CurveV2) BuyBase(start *uint256.Int, quoteIn *uint256.Int, fee uint32, proto uint16) (Trade, error) {
	if err := c.validateTrade(start, quoteIn, fee, proto); err != nil {
		return Trade{}, err
	}
	net, err := keep(quoteIn, fee)
	if err != nil {
		return Trade{}, err
	}
	pf, err := protocolFee(quoteIn, proto)
	if err != nil {
		return Trade{}, err
	}
	pos := *start
	rem := net
	walkedAll := true
	for _, s := range c.spans(start, &c.posMax) {
		if !s.lo.Slt(&s.hi) {
			continue
		}
		cost, sqrtLo, err := c.segmentValue(s, true)
		if err != nil {
			return Trade{}, err
		}
		if rem.Lt(&cost) {
			walkedAll = false
			if !rem.IsZero() {
				var target uint256.Int
				// (rem * Q - 1) / l with a checked multiply, as on chain.
				if _, ov := target.MulOverflow(&rem, uQ96); ov {
					return Trade{}, ErrOverflow
				}
				target.SubUint64(&target, 1)
				target.Div(&target, &c.anchors[s.side+1].liquidity)
				// The chain's `sLo + ...` is a checked add.
				if _, ov := target.AddOverflow(&target, &sqrtLo); ov {
					return Trade{}, ErrOverflow
				}
				last, err := c.LastLe(s.side, &target)
				if err != nil {
					return Trade{}, err
				}
				pos = iMin(s.hi, iMax(s.lo, last))
			}
			break
		}
		pos = s.hi
		rem.Sub(&rem, &cost)
	}
	if walkedAll && !rem.IsZero() {
		// Every span was affordable, so only the collar term can still cover net.
		span := i256SubToU256(&c.posMax, start)
		var collarCost uint256.Int
		if !start.Slt(&c.posMax) || mulDivUpOverflow(&collarCost, &span, &c.minPrice, uQ96) {
			return Trade{}, ErrInsufficientLiquidity
		}
		if net.Gt(&collarCost) {
			return Trade{}, ErrInsufficientLiquidity
		}
	}
	end := pos
	// _buyEnd: min(pos, start + toInt256(mulDiv(net, Q, pMinQ96))); both steps revert on overflow.
	var collar, collarEnd uint256.Int
	if mulDivDownOverflow(&collar, &net, uQ96, &c.minPrice) || collar.BitLen() > 255 {
		return Trade{}, ErrOverflow
	}
	end = iMin(pos, *collarEnd.Add(start, &collar))
	out := i256SubToU256(&end, start)
	var totalFee uint256.Int
	totalFee.Sub(quoteIn, &net)
	return Trade{Out: out, TotalFee: totalFee, ProtoFee: pf, EndNet: end}, nil
}

// MinInForOut returns the exact minimal uint128 input whose BuyBase/SellBase
// output covers targetOut on the curve (ignoring vault inventory and buckets).
// ok is false when targetOut exceeds the curve's reachable uint128 output.
func (c *CurveV2) MinInForOut(start *uint256.Int, targetOut *uint256.Int, buy bool, fee uint32, proto uint16) (uint256.Int, bool, error) {
	var zero uint256.Int
	if err := c.validateTrade(start, &zero, fee, proto); err != nil {
		return zero, false, err
	}
	if targetOut == nil || targetOut.IsZero() {
		return zero, false, ErrInvalidAmount
	}
	var keepPips uint256.Int
	keepPips.SetUint64(uint64(feeDenominator - fee))

	if buy {
		maxCurveOut := i256SubToU256(&c.posMax, start)
		if targetOut.Gt(&maxCurveOut) {
			return zero, false, nil
		}
		var targetI, end uint256.Int
		targetI = uint256.Int(*targetOut) // targetOut <= posMax - start <= 2^127
		end.Add(start, &targetI)
		netMin, err := c.buyCost(start, &end)
		if err != nil {
			if err == ErrOverflow {
				return zero, false, nil
			}
			return zero, false, err
		}
		var candIn uint256.Int
		if mulDivUpOverflow(&candIn, &netMin, uFeeScale, &keepPips) || candIn.Gt(uMaxUint128) {
			return zero, false, nil
		}
		return candIn, true, nil
	}

	maxCurveIn := i256SubToU256(start, &c.posMin)
	if maxCurveIn.Gt(uMaxUint128) {
		maxCurveIn = *uMaxUint128
	}
	var grossMin, collarMinIn uint256.Int
	if mulDivUpOverflow(&grossMin, targetOut, uFeeScale, &keepPips) {
		return zero, false, nil
	}
	if mulDivUpOverflow(&collarMinIn, &grossMin, uQ96, &c.maxPrice) || collarMinIn.Gt(&maxCurveIn) {
		return zero, false, nil
	}

	spans := c.spans(&c.posMin, start)
	rem := grossMin
	found := false
	var curveEnd uint256.Int
	for i := 2; i >= 0; i-- {
		s := spans[i]
		if !s.lo.Slt(&s.hi) {
			continue
		}
		val, _, err := c.segmentValue(s, false)
		if err != nil {
			return zero, false, err
		}
		if rem.Gt(&val) {
			rem.Sub(&rem, &val)
			continue
		}
		if rem.IsZero() {
			curveEnd = s.hi
			found = true
			break
		}
		hiSqrt, err := c.Price(&s.hi)
		if err != nil {
			return zero, false, err
		}
		var deltaSqrt uint256.Int
		if mulDivUpOverflow(&deltaSqrt, &rem, uQ96, &c.anchors[s.side+1].liquidity) || deltaSqrt.Gt(&hiSqrt) {
			return zero, false, nil
		}
		var targetSqrt uint256.Int
		targetSqrt.Sub(&hiSqrt, &deltaSqrt)
		last, err := c.LastLe(s.side, &targetSqrt)
		if err != nil {
			return zero, false, nil
		}
		curveEnd = iMin(s.hi, iMax(s.lo, last))
		found = true
		break
	}
	if !found {
		return zero, false, nil
	}
	curveMinIn := i256SubToU256(start, &curveEnd)
	candIn := uMax(collarMinIn, curveMinIn)
	if candIn.Gt(&maxCurveIn) {
		return zero, false, nil
	}
	return candIn, true, nil
}

// maxCurveBuyIn returns min(maxUint128, greatest quoteIn with keep(quoteIn, fee) <= buyCost(start, posMax)).
func (c *CurveV2) maxCurveBuyIn(start *uint256.Int, fee uint32) (uint256.Int, error) {
	cost, err := c.buyCost(start, &c.posMax)
	if err != nil {
		if err == ErrOverflow {
			return *uMaxUint128, nil
		}
		return uint256.Int{}, err
	}
	var costPlus1 uint256.Int
	if _, ov := costPlus1.AddOverflow(&cost, uOne); ov || !costPlus1.Lt(uMaxUint128) {
		return *uMaxUint128, nil
	}
	// costPlus1 < 2^128, so costPlus1 * feeScale < 2^148 fits in uint256.
	var num, keepPips, hi uint256.Int
	num.Mul(&costPlus1, uFeeScale)
	num.SubUint64(&num, 1)
	keepPips.SetUint64(uint64(feeDenominator - fee))
	hi.Div(&num, &keepPips)
	return uMin(hi, *uMaxUint128), nil
}

// MaxIn returns the greatest uint128 input reaching a positive output within
// the curve, outflow bucket and free outgoing balance. The free quote balance
// on a sell must also cover the newly accrued protocol fee.
func (c *CurveV2) MaxIn(start *uint256.Int, buy bool, fee uint32, proto uint16, bucket, free *uint256.Int) (uint256.Int, error) {
	var zero uint256.Int
	if err := c.validateTrade(start, &zero, fee, proto); err != nil {
		return zero, err
	}
	if bucket == nil || free == nil {
		return zero, ErrInvalidState
	}
	var hi uint256.Int
	quote := c.SellBase
	if buy {
		var err error
		hi, err = c.maxCurveBuyIn(start, fee)
		if err != nil {
			return zero, err
		}
		quote = c.BuyBase
	} else {
		hi = uMin(i256SubToU256(start, &c.posMin), *uMaxUint128)
	}

	var lo, mid, outAtLo uint256.Int
	for lo.Lt(&hi) {
		mid.Add(&lo, &hi)
		mid.AddUint64(&mid, 1)
		mid.Rsh(&mid, 1)
		trade, err := quote(start, &mid, fee, proto)
		if err != nil {
			return zero, err
		}
		debit := trade.Out
		if !buy {
			if _, ov := debit.AddOverflow(&debit, &trade.ProtoFee); ov {
				hi.SubUint64(&mid, 1)
				continue
			}
		}
		if trade.Out.Gt(bucket) || debit.Gt(free) {
			hi.SubUint64(&mid, 1)
		} else {
			lo = mid
			outAtLo = trade.Out
		}
	}
	if outAtLo.IsZero() {
		return zero, nil
	}
	return lo, nil
}
