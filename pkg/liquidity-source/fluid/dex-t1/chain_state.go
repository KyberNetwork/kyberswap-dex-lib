package dexT1

import (
	"math/big"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// Reserve derivation the pool reads from the Liquidity layer, so UpdateBalance evolves reserves
// wei-for-wei. Sources: poolT1 coreModule/helpers/coreHelpers.sol (_getCollateralReserves,
// _getDebtReserves, _calculateReservesOutsideRange, _calculateDebtReserves, _getLiquidityCollateral,
// _getLiquidityDebt). The math runs in uint256/int256; big.Int appears only at the boundary to the
// pre-existing reserve structs and the ABI-decoded ChainState words.

var (
	bI1e12 = bignumber.TenPowInt(12)
	bI1e50 = bignumber.TenPowInt(50)
	bI1e54 = bignumber.TenPowInt(54)
	bI1e25 = bignumber.TenPowInt(25)
	bI2e27 = new(big.Int).Mul(big.NewInt(2), bI1e27)

	du1e50 = toU256(bI1e50)
	du1e25 = toU256(bI1e25)
	du2e27 = toU256(bI2e27)
)

// decodeBigMath mirrors BigMathMinified: the amount occupies bits 1..64, stored as an 8-bit exponent
// in the low byte and a mantissa above it; bit 0 is the "with interest" flag. Tracker ABI edge.
func decodeBigMath(word *big.Int) (amount *big.Int, withInterest bool) {
	packed := new(big.Int).Rsh(word, 1)
	packed.And(packed, bignumber.NewBig("0xffffffffffffffff"))
	exp := new(big.Int).And(packed, big.NewInt(0xff)).Int64()
	mant := new(big.Int).Rsh(packed, 8)
	return mant.Lsh(mant, uint(exp)), word.Bit(0) == 1
}

// asI reinterprets a non-negative uint256 (< 2^255) as int256 without copying; the layouts match.
func asI(u *uint256.Int) *int256.Int { return (*int256.Int)(u) }

func absU(i *int256.Int) uint256.Int {
	if i.Sign() < 0 {
		var n int256.Int
		n.Neg(i)
		return uint256.Int(n)
	}
	return uint256.Int(*i)
}

// sFloorDiv is floor(num/den) for signed operands (den != 0). int256.Quo truncates toward zero, so
// subtract one when the result is negative and there is a remainder — matching big.Int.Div.
func sFloorDiv(num, den *int256.Int) int256.Int {
	var q, r, one int256.Int
	q.Quo(num, den)
	r.Rem(num, den)
	if !r.IsZero() && (num.Sign() < 0) != (den.Sign() < 0) {
		one.SetInt64(1)
		q.Sub(&q, &one)
	}
	return q
}

// sMulDivFloor is floor(x*y/den) at full precision for signed x, y and signed den != 0. The magnitude
// uses big256 (512-bit product); a negative result rounds the magnitude up (floor toward -inf).
func sMulDivFloor(x, y, den *int256.Int) int256.Int {
	ax, ay, ad := absU(x), absU(y), absU(den)
	negRes := ((x.Sign() < 0) != (y.Sign() < 0)) != (den.Sign() < 0)
	var q uint256.Int
	if negRes {
		big256.MulDivUp(&q, &ax, &ay, &ad)
	} else {
		big256.MulDivDown(&q, &ax, &ay, &ad)
	}
	res := int256.Int(q)
	if negRes {
		res.Neg(&res)
	}
	return res
}

// sMulChecked returns x*y as int256 with overflow detection, without mutating x or y. int256's
// MulOverflow negates negative operands in place, which corrupts aliased (x==y) or reused inputs and
// mis-flags squares of negatives, so the magnitude is multiplied in uint256 and the sign reapplied.
func sMulChecked(x, y *int256.Int) (int256.Int, bool) {
	ax, ay := absU(x), absU(y)
	var p uint256.Int
	if _, o := p.MulOverflow(&ax, &ay); o {
		return int256.Int{}, true
	}
	res := int256.Int(p)
	if res.Sign() < 0 { // magnitude >= 2^255 does not fit a positive int256
		return int256.Int{}, true
	}
	if (x.Sign() < 0) != (y.Sign() < 0) {
		res.Neg(&res)
	}
	return res, false
}

// liquidityAdjusted mirrors _getLiquidityCollateral / _getLiquidityDebt: apply the exchange price when
// interest is on (full-precision uint256 mulDiv), then normalize decimals via the shared helper.
func liquidityAdjusted(raw, exchangePrice *big.Int, withInterest bool, decimals int64) *big.Int {
	v := raw
	if withInterest {
		var r uint256.Int
		big256.MulDivDown(&r, big256.FromBig(raw), big256.FromBig(exchangePrice), &fu1e12)
		v = r.ToBig()
	}
	return toAdjustedAmount(v, decimals)
}

// calcReservesOutsideRange ports coreHelpers.sol _calculateReservesOutsideRange in uint256/int256.
// ok is false where the chain math would panic (zero divisor, negative square root, overflow).
func calcReservesOutsideRange(gp, pa, rx, ry *uint256.Int) (xa, yb int256.Int, ok bool) {
	var p1 int256.Int
	p1.Sub(asI(pa), asI(gp))
	if p1.IsZero() {
		return xa, yb, false
	}
	var n1, n2, num uint256.Int
	if _, o := n1.MulOverflow(gp, rx); o {
		return xa, yb, false
	}
	if _, o := n2.MulOverflow(ry, &fu1e27); o {
		return xa, yb, false
	}
	if _, o := num.AddOverflow(&n1, &n2); o {
		return xa, yb, false
	}
	var two int256.Int
	two.SetInt64(2)
	den, o := sMulChecked(&p1, &two)
	if o {
		return xa, yb, false
	}
	p2 := sFloorDiv(asI(&num), &den)

	var p3u uint256.Int
	if _, o := p3u.MulOverflow(rx, ry); o {
		return xa, yb, false
	}
	var p3 int256.Int
	if p3u.Cmp(&du1e50) < 0 {
		p3 = sMulDivFloor(asI(&p3u), asI(&fu1e27), &p1)
	} else {
		q := sFloorDiv(asI(&p3u), &p1)
		prod, ov := sMulChecked(&q, asI(&fu1e27))
		if ov {
			return xa, yb, false
		}
		p3 = prod
	}
	p2sq, ov := sMulChecked(&p2, &p2)
	if ov {
		return xa, yb, false
	}
	var arg int256.Int
	if _, o := arg.AddOverflow(&p3, &p2sq); o {
		return xa, yb, false
	}
	if arg.Sign() < 0 {
		return xa, yb, false
	}
	var sq int256.Int
	sq.Sqrt(&arg)
	xa.Add(&sq, &p2)
	yb = sMulDivFloor(&xa, asI(gp), asI(&fu1e27))
	return xa, yb, true
}

// calcDebtReserves ports coreHelpers.sol _calculateDebtReserves in uint256/int256. p1 uses truncated
// division (Solidity int division); the remaining divisions floor, matching the chain helpers.
func calcDebtReserves(gp, pb, dx, dy *uint256.Int) (rx, ry, irx, iry int256.Int, ok bool) {
	var a, b uint256.Int
	if _, o := a.MulOverflow(dx, gp); o {
		return rx, ry, irx, iry, false
	}
	if _, o := b.MulOverflow(dy, &fu1e27); o {
		return rx, ry, irx, iry, false
	}
	var m, p1 int256.Int
	m.Sub(asI(&a), asI(&b))
	p1.Quo(&m, asI(&du2e27)) // truncates toward zero

	var p2u uint256.Int
	if _, o := p2u.MulOverflow(dx, dy); o {
		return rx, ry, irx, iry, false
	}
	var p2 int256.Int
	if p2u.Cmp(&du1e50) < 0 {
		var r uint256.Int
		big256.MulDivDown(&r, &p2u, pb, &fu1e27)
		p2 = int256.Int(r)
	} else {
		var q, e uint256.Int
		q.Div(&p2u, &fu1e27)
		if _, o := e.MulOverflow(&q, pb); o {
			return rx, ry, irx, iry, false
		}
		p2 = int256.Int(e)
	}
	p1sq, ov := sMulChecked(&p1, &p1)
	if ov {
		return rx, ry, irx, iry, false
	}
	var arg int256.Int
	if _, o := arg.AddOverflow(&p2, &p1sq); o {
		return rx, ry, irx, iry, false
	}
	if arg.Sign() < 0 {
		return rx, ry, irx, iry, false
	}
	var sq int256.Int
	sq.Sqrt(&arg)
	ry.Add(&sq, &p1)
	if ry.Sign() <= 0 {
		return rx, ry, irx, iry, false
	}

	var ryE, dxpb uint256.Int
	if _, o := ryE.MulOverflow(asU(&ry), &fu1e27); o {
		return rx, ry, irx, iry, false
	}
	if _, o := dxpb.MulOverflow(dx, pb); o {
		return rx, ry, irx, iry, false
	}
	iry.Sub(asI(&ryE), asI(&dxpb))
	if iry.IsZero() {
		return rx, ry, irx, iry, false
	}
	if ry.Cmp(asI(&du1e25)) < 0 {
		// floor(ry * ry * 1e27 / iry); ry*1e27 fits, then full-precision signed mulDiv.
		iry = sMulDivFloor(asI(&ryE), &ry, &iry)
	} else {
		inner := sFloorDiv(&iry, asI(&fu1e27))
		if inner.IsZero() {
			return rx, ry, irx, iry, false
		}
		iry = sMulDivFloor(&ry, &ry, &inner)
	}
	irx = sMulDivFloor(&iry, asI(dx), &ry)
	irx.Sub(&irx, asI(dx))
	var den int256.Int
	den.Add(&iry, asI(dy))
	if den.IsZero() {
		return rx, ry, irx, iry, false
	}
	rx = sMulDivFloor(&irx, asI(dy), &den)
	return rx, ry, irx, iry, true
}

// asU reinterprets a non-negative int256 as uint256 without copying.
func asU(i *int256.Int) *uint256.Int { return (*uint256.Int)(i) }

// deriveReserves recomputes the adjusted collateral and debt reserves from raw Liquidity balances,
// exactly as the pool's getCollateralReserves / getDebtReserves do at a fixed price snapshot. Each
// side is derived only when its smart pool is enabled (dexVariables2 bits 0/1). Errors where the
// on-chain view would revert with an arithmetic panic (e.g. an enabled debt pool with no debt).
func (cs *ChainState) deriveReserves(dec0, dec1 int64) (CollateralReserves, DebtReserves, error) {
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
	fail := func() (CollateralReserves, DebtReserves, error) {
		return CollateralReserves{}, DebtReserves{}, ErrReservesMathPanic
	}
	gp := big256.FromBig(cs.GeometricMean)
	if cs.ColEnabled {
		real0 := liquidityAdjusted(cs.RawSupply0, cs.SupplyExPrice0, cs.Supply0Interest, dec0)
		real1 := liquidityAdjusted(cs.RawSupply1, cs.SupplyExPrice1, cs.Supply1Interest, dec1)
		if gp.Sign() == 0 {
			return fail()
		}
		r0, r1 := big256.FromBig(real0), big256.FromBig(real1)
		col = CollateralReserves{Token0RealReserves: real0, Token1RealReserves: real1}
		if gp.Cmp(&fu1e27) < 0 {
			xa, yb, ok := calcReservesOutsideRange(gp, big256.FromBig(cs.UpperRange), r0, r1)
			if !ok {
				return fail()
			}
			col.Token0ImaginaryReserves = new(big.Int).Add(xa.ToBig(), real0)
			col.Token1ImaginaryReserves = new(big.Int).Add(yb.ToBig(), real1)
		} else {
			lower := big256.FromBig(cs.LowerRange)
			if lower.Sign() == 0 {
				return fail()
			}
			var invGp, invLower uint256.Int
			invGp.Div(&fu1e54, gp)
			invLower.Div(&fu1e54, lower)
			xa, yb, ok := calcReservesOutsideRange(&invGp, &invLower, r1, r0)
			if !ok {
				return fail()
			}
			col.Token1ImaginaryReserves = new(big.Int).Add(xa.ToBig(), real1)
			col.Token0ImaginaryReserves = new(big.Int).Add(yb.ToBig(), real0)
		}
	}
	if cs.DebtEnabled {
		debt0 := liquidityAdjusted(cs.RawBorrow0, cs.BorrowExPrice0, cs.Borrow0Interest, dec0)
		debt1 := liquidityAdjusted(cs.RawBorrow1, cs.BorrowExPrice1, cs.Borrow1Interest, dec1)
		d0, d1 := big256.FromBig(debt0), big256.FromBig(debt1)
		debt = DebtReserves{Token0Debt: debt0, Token1Debt: debt1}
		if gp.Cmp(&fu1e27) < 0 {
			rx, ry, irx, iry, ok := calcDebtReserves(gp, big256.FromBig(cs.LowerRange), d0, d1)
			if !ok {
				return fail()
			}
			debt.Token0RealReserves, debt.Token1RealReserves = rx.ToBig(), ry.ToBig()
			debt.Token0ImaginaryReserves, debt.Token1ImaginaryReserves = irx.ToBig(), iry.ToBig()
		} else {
			upper := big256.FromBig(cs.UpperRange)
			if upper.Sign() == 0 {
				return fail()
			}
			var invGp, invUpper uint256.Int
			invGp.Div(&fu1e54, gp)
			invUpper.Div(&fu1e54, upper)
			rx, ry, irx, iry, ok := calcDebtReserves(&invGp, &invUpper, d1, d0)
			if !ok {
				return fail()
			}
			debt.Token1RealReserves, debt.Token0RealReserves = rx.ToBig(), ry.ToBig()
			debt.Token1ImaginaryReserves, debt.Token0ImaginaryReserves = irx.ToBig(), iry.ToBig()
		}
	}
	return col, debt, nil
}

// clone is a struct copy: every evolve path is copy-on-write (cowWord returns a new pointer,
// evolveOracleU assigns new values), so the big.Int words are never mutated in place and can be shared.
func (cs *ChainState) clone() *ChainState {
	if cs == nil {
		return nil
	}
	c := *cs
	return &c
}
