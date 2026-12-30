package liquistatefun

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// A port of BondingCurve: a constant product over a virtual quote reserve,
//
//	tokenOut = tokenReserve * net / (virtualQuote + realQuote + net)
//	gross    = (virtualQuote + realQuote) * tokenIn / (tokenReserve + tokenIn)
//
// with the coin's fee (0-5%) on the quote leg of both sides and, for buys in the first five
// seconds, an opening fee taken first. Every division floors, exactly as on chain (Math.mulDiv
// for the curve, plain checked a*b/c for the fees).

var (
	bpsU = uint256.NewInt(bpsDenom)
	wad  = uint256.NewInt(1e18)
)

type curveState struct {
	virtualQuote uint256.Int
	launchSupply uint256.Int
	gradMcapUsd  uint256.Int
	realQuote    uint256.Int
	tokenReserve uint256.Int
	priceUsd     uint256.Int
	launchedAt   uint64
	feeBps       uint64
}

// openingFeeBpsAt is BondingCurve.snipeBps. The chain never sees a timestamp before launchedAt; a
// clock behind it is read as the curve's first second, the side that never overstates the output.
func (c *curveState) openingFeeBpsAt(now uint64) uint64 {
	elapsed := uint64(0)
	if now > c.launchedAt {
		elapsed = now - c.launchedAt
	}
	if elapsed >= openingFeeSeconds {
		return 0
	}
	return openingFeeStartBps * (openingFeeSeconds - elapsed) / openingFeeSeconds
}

func mulBps(res, amount *uint256.Int, bps uint64) error {
	if bps == 0 {
		res.Clear()
		return nil
	}
	var b uint256.Int
	b.SetUint64(bps)
	if _, overflow := res.MulOverflow(amount, &b); overflow {
		return ErrArithmetic
	}
	res.Div(res, bpsU)
	return nil
}

// feeParts is BondingCurve._taxParts for a buyer that is not exempt (the router never is): the
// opening fee first, then the coin's fee on what is left.
func (c *curveState) feeParts(amount *uint256.Int, now uint64) (regular, opening uint256.Int, err error) {
	if err = mulBps(&opening, amount, c.openingFeeBpsAt(now)); err != nil {
		return
	}
	var rest uint256.Int
	rest.Sub(amount, &opening)
	err = mulBps(&regular, &rest, c.feeBps)
	return
}

func (c *curveState) quoteReserve() (q uint256.Int, err error) {
	if _, overflow := q.AddOverflow(&c.virtualQuote, &c.realQuote); overflow {
		err = ErrArithmetic
	}
	return
}

// quoteBuy is BondingCurve.quoteBuy / _buy: coins out, and the coin's fee and the opening fee, both
// taken from amountIn. Nothing is refunded.
func (c *curveState) quoteBuy(amountIn *uint256.Int, now uint64) (tokenOut, regular, opening uint256.Int, err error) {
	if amountIn.IsZero() {
		err = ErrZeroAmount
		return
	}
	if regular, opening, err = c.feeParts(amountIn, now); err != nil {
		return
	}
	var net, q, den uint256.Int
	net.Sub(amountIn, &regular)
	net.Sub(&net, &opening)
	if net.IsZero() {
		err = ErrInsufficientTokens
		return
	}
	if q, err = c.quoteReserve(); err != nil {
		return
	}
	if _, overflow := den.AddOverflow(&q, &net); overflow {
		err = ErrArithmetic
		return
	}
	if _, overflow := tokenOut.MulDivOverflow(&c.tokenReserve, &net, &den); overflow {
		err = ErrArithmetic
		return
	}
	if tokenOut.IsZero() {
		err = ErrInsufficientTokens
	}
	return
}

// graduatesAt is the check _buy runs after every buy: marketCapUsd() >= gradMcapUsd, with
// marketCapUsd = mulDiv(mulDiv(virtualQuote + realQuote, price, 1e18), launchSupply, tokenReserve).
func (c *curveState) graduatesAt(realQuote, tokenReserve *uint256.Int) (bool, error) {
	if c.priceUsd.IsZero() {
		return false, ErrOraclePrice
	}
	if tokenReserve.IsZero() {
		return false, ErrArithmetic
	}
	var q, usd, mcap uint256.Int
	if _, overflow := q.AddOverflow(&c.virtualQuote, realQuote); overflow {
		return false, ErrArithmetic
	}
	if _, overflow := usd.MulDivOverflow(&q, &c.priceUsd, wad); overflow {
		return false, ErrArithmetic
	}
	if _, overflow := mcap.MulDivOverflow(&usd, &c.launchSupply, tokenReserve); overflow {
		return false, ErrArithmetic
	}
	return !mcap.Lt(&c.gradMcapUsd), nil
}

// quoteSell is BondingCurve.sell: ETH out after the coin's fee, the fee, and the gross amount the
// curve gives up. A sell whose gross exceeds the curve's real quote reverts on chain.
func (c *curveState) quoteSell(tokenIn *uint256.Int) (quoteOut, fee, gross uint256.Int, err error) {
	if tokenIn.IsZero() {
		err = ErrZeroAmount
		return
	}
	var q, den uint256.Int
	if q, err = c.quoteReserve(); err != nil {
		return
	}
	if _, overflow := den.AddOverflow(&c.tokenReserve, tokenIn); overflow {
		err = ErrArithmetic
		return
	}
	if _, overflow := gross.MulDivOverflow(&q, tokenIn, &den); overflow {
		err = ErrArithmetic
		return
	}
	if gross.IsZero() || gross.Gt(&c.realQuote) {
		err = ErrInsufficientRealQuote
		return
	}
	if err = mulBps(&fee, &gross, c.feeBps); err != nil {
		return
	}
	quoteOut.Sub(&gross, &fee)
	if quoteOut.IsZero() {
		err = ErrZeroAmount
	}
	return
}

// grossForNet is the smallest x with x - floor(x*feeBps/1e4) >= net. That function of x is
// non-decreasing, so start from ceil(net*1e4/(1e4-feeBps)) and step down while it still covers net.
func grossForNet(net *uint256.Int, feeBps uint64) (x uint256.Int, err error) {
	if feeBps >= bpsDenom {
		err = ErrArithmetic
		return
	}
	var keep, num uint256.Int
	keep.SetUint64(bpsDenom - feeBps)
	if _, overflow := num.MulOverflow(net, bpsU); overflow {
		err = ErrArithmetic
		return
	}
	num.AddUint64(&num, keep.Uint64()-1)
	x.Div(&num, &keep)
	afterFee := func(v *uint256.Int) (uint256.Int, error) {
		var f, r uint256.Int
		if e := mulBps(&f, v, feeBps); e != nil {
			return r, e
		}
		r.Sub(v, &f)
		return r, nil
	}
	for !x.IsZero() {
		var prev uint256.Int
		prev.SubUint64(&x, 1)
		got, e := afterFee(&prev)
		if e != nil || got.Lt(net) {
			break
		}
		x.Set(&prev)
	}
	for {
		got, e := afterFee(&x)
		if e != nil {
			err = e
			return
		}
		if !got.Lt(net) {
			return
		}
		x.AddUint64(&x, 1)
	}
}

// buyAmountIn is the exact-out inverse of quoteBuy past the opening window: the smallest ETH in
// that buys at least tokenOut coins.
func (c *curveState) buyAmountIn(tokenOut *uint256.Int, now uint64) (amountIn uint256.Int, err error) {
	if tokenOut.IsZero() {
		err = ErrZeroAmount
		return
	}
	if c.openingFeeBpsAt(now) != 0 {
		err = ErrCurveTooYoung
		return
	}
	if !tokenOut.Lt(&c.tokenReserve) {
		err = ErrInsufficientTokens
		return
	}
	// floor(T*net/(Q+net)) >= out  <=>  net >= ceil(out*Q/(T-out))
	var q, rest, net uint256.Int
	if q, err = c.quoteReserve(); err != nil {
		return
	}
	rest.Sub(&c.tokenReserve, tokenOut)
	big256.MulDivUp(&net, tokenOut, &q, &rest)
	return grossForNet(&net, c.feeBps)
}

// sellAmountIn is the exact-out inverse of quoteSell: the fewest coins that pay at least quoteOut.
func (c *curveState) sellAmountIn(quoteOut *uint256.Int) (tokenIn uint256.Int, err error) {
	if quoteOut.IsZero() {
		err = ErrZeroAmount
		return
	}
	gross, err := grossForNet(quoteOut, c.feeBps)
	if err != nil {
		return
	}
	if gross.Gt(&c.realQuote) {
		err = ErrInsufficientRealQuote
		return
	}
	// floor(Q*t/(T+t)) >= g  <=>  t*(Q-g) >= g*T  <=>  t >= ceil(g*T/(Q-g))
	var q, rest uint256.Int
	if q, err = c.quoteReserve(); err != nil {
		return
	}
	rest.Sub(&q, &gross) // gross <= realQuote < q
	big256.MulDivUp(&tokenIn, &gross, &c.tokenReserve, &rest)
	return
}
