package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/supplyindex"
)

// The reserve and fee ledger a swap commits to (UniPoolPairState), and the curve's scale bound (UniPoolPairUtils).

// debitReserveOutflow folds a pricing-reserve outflow out of the side's reserve shares, total supply shares and
// banked dust, carrying the reserve's remnant as dust when the debit burns every reserve share.
//
// port of UniPoolPairState._debitReserveOutflow.
func (x *call) debitReserveOutflow(side uint8, amount *uint256.Int) {
	t := &x.s.Token[side]
	reserveShares := t.ReserveShares
	shares, newDust, newFraction := supplyindex.FoldReserveOutflow(amount, &reserveShares, &t.ReserveDust,
		&t.ReserveDustFraction, &t.SupplyIndex)
	// uint256 reserveSharesAfter = reserveShares - shares; totalSupplySharesAfter = token.totalSupplyShares - shares
	reserveSharesAfter := fp.Sub(&reserveShares, &shares)
	totalSupplySharesAfter := fp.Sub(&t.TotalSupplyShares, &shares)
	// depletion re-bank: every share burned, the pricing reserve's remnant (already debited by the caller) is dust
	if reserveSharesAfter.IsZero() {
		newDust = fp.Max(&newDust, &t.PricingReserve)
	}
	reserveDustAfter := fp.ToUint128(&newDust)
	// every check ran before the writes
	t.ReserveShares = low128(&reserveSharesAfter)
	t.ReserveDust = reserveDustAfter
	t.TotalSupplyShares = low160(&totalSupplySharesAfter)
	t.ReserveDustFraction = low96(&newFraction)
}

// creditProtocolFee raises the side's realized protocol fee pot by fee (a uint128 word); a pot past uint128 is
// held at the cap and the excess taken off the uncashed interest cut (Panic(0x11) when that cut is smaller).
//
// port of UniPoolPairState._creditProtocolFee.
func (x *call) creditProtocolFee(side uint8, fee *uint256.Int) {
	t := &x.s.Token[side]
	// uint256 pot = uint256(token.protocolFeesAccumulated) + fee
	pot := fp.Add(&t.ProtocolFeesAccumulated, fee)
	if pot.Gt(&maxUint128) {
		// token.unrealizedInterestCut -= uint128(pot - type(uint128).max): a checked uint128 subtraction
		excess := fp.Sub(&pot, &maxUint128)
		excess = low128(&excess)
		t.UnrealizedInterestCut = fp.Sub(&t.UnrealizedInterestCut, &excess)
		pot = maxUint128
	}
	t.ProtocolFeesAccumulated = low128(&pot)
}

// collateralFoldWithinDomain reports whether both sides' pricing reserves plus escrowed collateral stay within the
// curve's scale bound at priceScale, on the committed reserves.
//
// port of UniPoolPairUtils._collateralFoldWithinDomain.
func (x *call) collateralFoldWithinDomain(priceScale *uint256.Int) bool {
	return x.collateralFoldWithinDomainAt(priceScale, &x.s.Token[0].PricingReserve, &x.s.Token[1].PricingReserve)
}

// collateralFoldWithinDomainAt is collateralFoldWithinDomain on the given pricing reserves.
//
// port of UniPoolPairUtils._collateralFoldWithinDomainAt.
func (x *call) collateralFoldWithinDomainAt(priceScale, reserve0, reserve1 *uint256.Int) bool {
	p := &x.s.Pair
	// uint256 fold0 = (reserve0 + s.token0.collateralBalance) * s.precision0
	fold0 := fp.Add(reserve0, &x.s.Token[0].CollateralBalance)
	precision0 := word(p.Precision0)
	fold0 = fp.Mul(&fold0, &precision0)
	if fold0.Gt(curve.MaxD) {
		return false
	}
	// uint256 fold1 = reserve1 + s.token1.collateralBalance
	fold1 := fp.Add(reserve1, &x.s.Token[1].CollateralBalance)
	if fold1.Gt(&maxUint128) {
		return false
	}
	// ok_ = fold1 * s.precision1 <= (MAX_D - fold0) * WAD / priceScale
	precision1 := word(p.Precision1)
	lhs := fp.Mul(&fold1, &precision1)
	room := fp.Sub(curve.MaxD, &fold0)
	rhs := fp.Mul(&room, fp.WAD)
	rhs = fp.Div(&rhs, priceScale)
	return !lhs.Gt(&rhs)
}

// low160 is the explicit `uint160(x)`: the low 160 bits.
func low160(x *uint256.Int) uint256.Int {
	z := *x
	z[2] &= 1<<32 - 1
	z[3] = 0
	return z
}
