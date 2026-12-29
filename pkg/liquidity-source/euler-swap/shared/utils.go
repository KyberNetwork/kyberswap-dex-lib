package shared

import (
	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var sixtyThree = uint256.NewInt(63)

// QuotePrice is a stored price from an oracle quote for QuoteAmount: the quote itself, or 0 for a call that
// returned none.
func QuotePrice(quote *uint256.Int) *uint256.Int {
	if quote == nil {
		return new(uint256.Int)
	}
	return quote
}

func ConvertToAssets(shares, totalAssets, totalSupply *uint256.Int) *uint256.Int {
	if shares == nil {
		return new(uint256.Int)
	}
	// A nil total means the vault's balances were never fetched (e.g. the
	// controller-only vault v2's pool_tracker appends past the batch RPC has no
	// totalAssets/totalSupply call), and a zero supply means no shares are
	// outstanding — in both cases assets == shares 1:1.
	if totalSupply == nil || totalAssets == nil || totalSupply.IsZero() {
		return shares
	}
	// (shares * (totalAssets + VirtualAmount)) / (totalSupply + VirtualAmount)
	var num, den uint256.Int
	return big256.MulDivDown(new(uint256.Int), shares, num.Add(totalAssets, VirtualAmount),
		den.Add(totalSupply, VirtualAmount))
}

func SubTill0(amt, sub *uint256.Int) *uint256.Int {
	if sub == nil || sub.Sign() == 0 {
		return amt
	}
	if amt == nil || sub.Cmp(amt) >= 0 {
		return big256.U0
	}
	return new(uint256.Int).Sub(amt, sub)
}

func DecodeCap(amountCap *uint256.Int) *uint256.Int {
	if amountCap.IsZero() {
		return new(uint256.Int).Set(big256.UMax)
	}

	var powerBits, tenToPower, multiplier uint256.Int
	powerBits.And(amountCap, sixtyThree)
	tenToPower.Exp(big256.U10, &powerBits)
	multiplier.Rsh(amountCap, 6)

	amountCap.Mul(&tenToPower, &multiplier)
	return amountCap.Div(amountCap, big256.U100)
}
