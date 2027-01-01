package monolith

import "github.com/holiman/uint256"

// rpow mirrors SUsds._rpow with base RAY; overflow checks revert on chain.
func rpow(x *uint256.Int, n uint64) (z uint256.Int, err error) {
	if x.IsZero() {
		if n == 0 {
			z.Set(ray)
		}
		return z, nil
	}
	var xx, zx uint256.Int
	var half uint256.Int
	half.Rsh(ray, 1)
	var xv uint256.Int
	xv.Set(x)
	if n%2 == 0 {
		z.Set(ray)
	} else {
		z.Set(x)
	}
	for n /= 2; n != 0; n /= 2 {
		if _, o := xx.MulOverflow(&xv, &xv); o {
			return z, ErrOverflow
		}
		if _, o := xx.AddOverflow(&xx, &half); o {
			return z, ErrOverflow
		}
		xv.Div(&xx, ray)
		if n%2 == 1 {
			if _, o := zx.MulOverflow(&z, &xv); o {
				return z, ErrOverflow
			}
			if _, o := zx.AddOverflow(&zx, &half); o {
				return z, ErrOverflow
			}
			z.Div(&zx, ray)
		}
	}
	return z, nil
}

// chiAt mirrors SUsds' view chi: the stored chi grown by ssr since rho.
func chiAt(chi, ssr *uint256.Int, rho, now uint64) (res uint256.Int, err error) {
	if now <= rho {
		return *chi, nil
	}
	if res, err = rpow(ssr, now-rho); err != nil {
		return res, err
	}
	if _, o := res.MulOverflow(&res, chi); o {
		return res, ErrOverflow
	}
	return *res.Div(&res, ray), nil
}

// buyFeeBps mirrors Lender.getBuyFeeBps: 0 until the halfway point to the deadline, then
// ramps to 100 bps.
func buyFeeBps(deploy, deadline, now uint64) uint64 {
	half := deploy + (deadline-deploy)/2
	if now >= deadline || now < half {
		return 0
	}
	ramp := deadline - half
	if ramp == 0 {
		return 100
	}
	return min((now-half)*100/ramp, 100)
}
