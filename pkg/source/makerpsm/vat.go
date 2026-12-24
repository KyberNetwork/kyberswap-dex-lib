package makerpsm

import (
	"errors"

	"github.com/holiman/uint256"
)

var (
	ErrDebtCeilingExceeded = errors.New("vat: debt ceiling exceeded")
)

// Vat implements Vat contract
// https://github.com/makerdao/dss/blob/master/src/vat.sol

// validateSellingGem implements validation when dart > 0 in frob
// https://github.com/makerdao/dss/blob/master/src/vat.sol#L143
func (v *Vat) validateSellingGem(dart *uint256.Int) error {
	var newIlkArt, product, newDebt uint256.Int
	_, overflow := newIlkArt.AddOverflow(v.ILK.Art, dart)

	// newIlkArt * ilkRate > ilkLine
	if _, mulOverflow := product.MulOverflow(&newIlkArt, v.ILK.Rate); overflow || mulOverflow || product.Gt(v.ILK.Line) {
		return ErrDebtCeilingExceeded
	}

	_, overflow = product.MulOverflow(v.ILK.Rate, dart)
	if _, addOverflow := newDebt.AddOverflow(v.Debt, &product); overflow || addOverflow || newDebt.Gt(v.Line) {
		return ErrDebtCeilingExceeded
	}

	return nil
}

// validateBuyingGem implements validation when dart < 0 in frob
// https://github.com/makerdao/dss/blob/master/src/vat.sol#L143
func (v *Vat) validateBuyingGem(dart *uint256.Int) error {
	if dart.Gt(v.ILK.Art) {
		return ErrDebtCeilingExceeded
	}

	return nil
}

func (v *Vat) updateBalanceSellingGem(dart *uint256.Int) {
	v.ILK.Art = new(uint256.Int).Add(v.ILK.Art, dart)
	v.Debt = new(uint256.Int).Add(v.Debt, new(uint256.Int).Mul(v.ILK.Rate, dart))
}

func (v *Vat) updateBalanceBuyingGem(dart *uint256.Int) {
	v.ILK.Art = new(uint256.Int).Sub(v.ILK.Art, dart)
}
