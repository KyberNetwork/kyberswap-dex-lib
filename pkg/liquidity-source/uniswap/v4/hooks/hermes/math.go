package hermes

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/uniswapv3-sdk-uint256/constants"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// poolState is HermesHook.PoolState: slot0.sqrtPriceX96, the in-range liquidity and slot0.lpFee.
type poolState struct {
	SqrtP uint256.Int `json:"p"`
	Liq   uint256.Int `json:"l"`
	LpFee uint32      `json:"f"`
}

// size is HermesHook._size: the token amount that brings the cheap (C) and dear (D) pools' marginal
// prices together net of both fees. ok is false where the contract returns 0 or reverts.
func size(quoteIs0 bool, c, d *poolState) (amt uint256.Int, ok bool) {
	if c.LpFee >= 1e6 || d.LpFee >= 1e6 {
		return amt, false
	}
	var oneD, k, tmp, den uint256.Int
	oneD.SetUint64(uint64(1e6 - d.LpFee))
	k.Mul(tmp.SetUint64(uint64(1e6-c.LpFee)), &oneD)
	k.Sqrt(k.Mul(&k, big256.TenPow(24))) // <= 1e36
	if !quoteIs0 {
		var uC, uDk uint256.Int
		big256.MulDivDown(&uC, uQ96, u1e18, &c.SqrtP)
		big256.MulDivDown(&uDk, uQ96, u1e18, &d.SqrtP)
		big256.MulDivDown(&uDk, &uDk, u1e18, &k)
		if !uC.Gt(&uDk) {
			return amt, false
		}
		// 1e36 / lC + mulDiv(oneD * 1e30, 1e18, k * lD); k * lD < 2^188
		big256.MulDivDown(&den, tmp.Mul(&oneD, u1e30), u1e18, amt.Mul(&k, &d.Liq))
		den.Add(&den, tmp.Div(u1e36, &c.Liq))
		if den.IsZero() {
			return amt, false
		}
		big256.MulDivDown(&amt, uC.Sub(&uC, &uDk), u1e18, &den)
		return amt, true
	}
	var num uint256.Int
	big256.MulDivDown(&num, &c.SqrtP, &k, u1e18)
	if !num.Gt(&d.SqrtP) {
		return amt, false
	}
	big256.MulDivDown(&num, num.Sub(&num, &d.SqrtP), u1e18, uQ96)
	den.Div(den.Mul(&oneD, u1e30), &d.Liq)
	den.Add(&den, tmp.Div(tmp.Mul(&k, u1e18), &c.Liq))
	if den.IsZero() {
		return amt, false
	}
	big256.MulDivDown(&amt, &num, u1e18, &den)
	return amt, true
}

// capture is the arbitrage HermesHook runs from the sister price sqrtP: the sister leg pays in and takes
// out, trading in direction zeroForOne, and leaves the sister price at sister.
type capture struct {
	zeroForOne bool
	in, out    uint256.Int
	sister     uint256.Int
}

// planCapture mirrors HermesHook._plan and _arb. ok is false where the on-chain attempt does nothing or
// rolls back (nothing to close, partial fill). The main leg ignores what the main pool's own hook takes.
func planCapture(quoteIs0 bool, sister, main *poolState, sqrtP *uint256.Int, protocolFee uint32) (c capture, ok bool) {
	if sister.Liq.IsZero() || main.Liq.IsZero() || sqrtP.Eq(&main.SqrtP) {
		return c, false
	}
	// token c0 (quote c1): lower sqrtP = cheaper token. token c1 (quote c0): higher sqrtP = cheaper.
	sisterCheap := sqrtP.Lt(&main.SqrtP)
	if quoteIs0 {
		sisterCheap = sqrtP.Gt(&main.SqrtP)
	}
	// cheap sister: the capture pays quote for token; dear sister: it sells token into the sister
	c.zeroForOne = sisterCheap == quoteIs0
	if c.zeroForOne { // ProtocolFeeLibrary: the low 12 bits are zeroForOne's
		protocolFee &= 0xfff
	} else {
		protocolFee >>= 12
	}
	sisterFee := uint32(uniswapv4.CalculateSwapFee(uniswapv4.FeeAmount(protocolFee), uniswapv4.FeeAmount(sister.LpFee)))
	s := *sister
	s.SqrtP = *sqrtP
	cheap, dear := &s, main
	if !sisterCheap {
		cheap, dear = main, &s
	}
	amt, ok := size(quoteIs0, cheap, dear)
	if !ok {
		return c, false
	}
	amt.Div(amt.Mul(&amt, big256.U9), big256.U10) // stay inside active ranges
	if amt.IsZero() || amt.BitLen() > 127 {
		return c, false
	}

	// sister leg: exact-out of `amt` token from a cheap sister, else exact-in of it
	if c.in, c.out, ok = step(&c.sister, &s, &main.SqrtP, sisterFee, &amt, sisterCheap); !ok {
		return c, false
	}
	// the main leg, the reverse trade, must fill too
	var next uint256.Int
	_, _, ok = step(&next, main, sqrtP, main.LpFee, &amt, !sisterCheap)
	return c, ok
}

// step is one constant-liquidity swap of exactly amt (the output if exactOut) from p, stopped at limit.
// The token must net to zero across both legs on chain, so a leg that stops short rolls back.
func step(next *uint256.Int, p *poolState, limit *uint256.Int, fee uint32, amt *uint256.Int,
	exactOut bool) (in, out uint256.Int, ok bool) {
	if fee >= 1e6 {
		return in, out, false
	}
	remaining := *amt
	if exactOut {
		remaining.Neg(amt)
	}
	var feeAmt uint256.Int
	if v3Utils.ComputeSwapStep(&p.SqrtP, limit, &p.Liq, (*v3Utils.Int256)(&remaining), constants.FeeAmount(fee),
		next, &in, &out, &feeAmt) != nil {
		return in, out, false
	}
	in.Add(&in, &feeAmt)
	if (exactOut && out.Lt(amt)) || (!exactOut && in.Lt(amt)) {
		return in, out, false
	}
	return in, out, true
}
