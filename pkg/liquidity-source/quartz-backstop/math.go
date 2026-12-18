package quartzbackstop

import (
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Constants of QuartzBackstopVault and BackstopCurve.
var (
	uBps             = uint256.NewInt(10_000)
	uMinDiscountBps  = uint256.NewInt(35)
	uKinkDiscountBps = uint256.NewInt(100)
	uUKinkBps        = uint256.NewInt(7_500)
	uMaxUtilBps      = uint256.NewInt(9_000)
	uSingleBuyBps    = uint256.NewInt(2_000)
	uEpochBuyBps     = uint256.NewInt(5_000)
	uScale           = uint256.NewInt(100_000_000) // 1e4 (bps) * 1e4 (x = face * 1e4)
	uMaxTenor        = uint256.NewInt(8 * 24 * 3600)
	uKinkMinusMin    = uint256.NewInt(100 - 35)      // KINK_DISCOUNT_BPS - MIN_DISCOUNT_BPS
	uMaxMinusKink    = uint256.NewInt(300 - 100)     // MAX_DISCOUNT_BPS - KINK_DISCOUNT_BPS
	uUtilSpanBps     = uint256.NewInt(9_000 - 7_500) // MAX_UTILIZATION_BPS - U_KINK_BPS
)

// Solidity 0.8 checked arithmetic and OpenZeppelin Math: every overflow the chain reverts on is
// ErrOverflow here.

func mul(x, y *uint256.Int) (z uint256.Int, err error) {
	if _, overflow := z.MulOverflow(x, y); overflow {
		err = ErrOverflow
	}
	return
}

func add(x, y *uint256.Int) (z uint256.Int, err error) {
	if _, overflow := z.AddOverflow(x, y); overflow {
		err = ErrOverflow
	}
	return
}

// ceilDiv is Math.ceilDiv for b != 0: a == 0 ? 0 : (a - 1) / b + 1.
func ceilDiv(a, b *uint256.Int) uint256.Int {
	var q, r uint256.Int
	if q.DivMod(a, b, &r); !r.IsZero() {
		q.AddUint64(&q, 1)
	}
	return q
}

// mulDivDown is Math.mulDiv(x, y, d) for d != 0: full 512-bit product, an error where the
// quotient does not fit (the chain reverts).
func mulDivDown(x, y, d *uint256.Int) (z uint256.Int, err error) {
	if _, overflow := z.MulDivOverflow(x, y, d); overflow {
		err = ErrOverflow
	}
	return
}

// mulDivUp is Math.mulDiv(x, y, d, Rounding.Ceil) for d != 0.
func mulDivUp(x, y, d *uint256.Int) (z uint256.Int, err error) {
	if v3Utils.MulDivRoundingUpV2(x, y, d, &z) != nil {
		err = ErrOverflow
	}
	return
}

// withinCap is BackstopCurve.withinCap: (pendingFace + face) * 1e4 <= t * 9000.
func withinCap(pendingFace, face, t *uint256.Int) (bool, error) {
	sum, err := add(pendingFace, face)
	if err != nil {
		return false, err
	}
	lhs, err := mul(&sum, uBps)
	if err != nil {
		return false, err
	}
	rhs, err := mul(t, uMaxUtilBps)
	if err != nil {
		return false, err
	}
	return !lhs.Gt(&rhs), nil
}

// discount is BackstopCurve.discount: the integral of the marginal discount over [P, P + face] in
// x = face * 1e4 coordinates, each term rounded up on its own. The caller has checked withinCap and
// t != 0.
func discount(pendingFace, face, t *uint256.Int) (d uint256.Int, err error) {
	xa, err := mul(pendingFace, uBps)
	if err != nil {
		return d, err
	}
	sum, err := add(pendingFace, face)
	if err != nil {
		return d, err
	}
	xb, err := mul(&sum, uBps)
	if err != nil {
		return d, err
	}
	xk, err := mul(t, uUKinkBps)
	if err != nil {
		return d, err
	}

	if xa.Lt(&xk) {
		hi := big256.Min(&xb, &xk)
		var w uint256.Int
		w.Sub(hi, &xa)
		if d, err = segment(&w, uMinDiscountBps, uKinkMinusMin, hi, &xa, &xk); err != nil {
			return d, err
		}
	}
	if xb.Gt(&xk) {
		lo := big256.Max(&xa, &xk)
		var w, above, loAbove uint256.Int
		w.Sub(&xb, lo)
		span, err := mul(t, uUtilSpanBps)
		if err != nil {
			return d, err
		}
		above.Sub(&xb, &xk)
		loAbove.Sub(lo, &xk)
		part, err := segment(&w, uKinkDiscountBps, uMaxMinusKink, &above, &loAbove, &span)
		if err != nil {
			return d, err
		}
		if d, err = add(&d, &part); err != nil {
			return d, err
		}
	}
	return d, nil
}

// segment is one segment of the integral:
// ceilDiv(base * w, SCALE) + mulDiv(slope * w, s1 + s2, 2 * width * SCALE, Ceil).
func segment(w, base, slope, s1, s2, width *uint256.Int) (uint256.Int, error) {
	var zero uint256.Int
	bw, err := mul(base, w)
	if err != nil {
		return zero, err
	}
	first := ceilDiv(&bw, uScale)
	sw, err := mul(slope, w)
	if err != nil {
		return zero, err
	}
	s, err := add(s1, s2)
	if err != nil {
		return zero, err
	}
	den, err := mul(width, big256.U2)
	if err != nil {
		return zero, err
	}
	if den, err = mul(&den, uScale); err != nil {
		return zero, err
	}
	second, err := mulDivUp(&sw, &s, &den)
	if err != nil {
		return zero, err
	}
	return add(&first, &second)
}

// shareFace is the source's own preview: previewRedeem for a cooldown vault (OpenZeppelin ERC4626,
// decimals offset 0: shares * (totalAssets + 1) / (totalSupply + 1), rounded down) and
// convertToAssets for the Axis vault (supply == 0 ? shares : shares * totalAssets / totalSupply,
// rounded down). ok is false where the source would revert.
func shareFace(kind uint8, shares, totalAssets, totalSupply *uint256.Int) (face uint256.Int, ok bool) {
	var err error
	switch kind {
	case kindCooldown:
		var a, s uint256.Int
		if _, overflow := a.AddOverflow(totalAssets, big256.U1); overflow {
			return face, false
		}
		if _, overflow := s.AddOverflow(totalSupply, big256.U1); overflow {
			return face, false
		}
		face, err = mulDivDown(shares, &a, &s)
	case kindAxis:
		if totalSupply.IsZero() {
			return *shares, true
		}
		face, err = mulDivDown(shares, totalAssets, totalSupply)
	default:
		return face, false
	}
	return face, err == nil
}

// sharesForFace is the fewest shares whose shareFace is at least face; ok is false when no amount
// of shares reaches it. floor(s * a / b) >= f exactly when s * a >= f * b, so s = ceil(f * b / a).
func sharesForFace(kind uint8, face, totalAssets, totalSupply *uint256.Int) (shares uint256.Int, ok bool) {
	var err error
	switch kind {
	case kindCooldown:
		var a, s uint256.Int
		if _, overflow := a.AddOverflow(totalAssets, big256.U1); overflow {
			return shares, false
		}
		if _, overflow := s.AddOverflow(totalSupply, big256.U1); overflow {
			return shares, false
		}
		shares, err = mulDivUp(face, &s, &a)
	case kindAxis:
		if totalSupply.IsZero() {
			return *face, true
		}
		if totalAssets.IsZero() {
			return shares, false
		}
		shares, err = mulDivUp(face, totalSupply, totalAssets)
	default:
		return shares, false
	}
	return shares, err == nil
}
