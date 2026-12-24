package platypus

import (
	"github.com/holiman/uint256"
)

// The cash and liability pointers are replaced, never changed in place: CloneState copies them.

func (a *Asset) addCash(amount *uint256.Int) {
	a.Cash = new(uint256.Int).Add(a.Cash, amount)
}

// removeCash floors at zero: the contract reverts, and a zero cash refuses later quotes as a negative one did.
func (a *Asset) removeCash(amount *uint256.Int) {
	cash, underflow := new(uint256.Int).SubOverflow(a.Cash, amount)
	if underflow {
		cash.Clear()
	}
	a.Cash = cash
}

func (a *Asset) addLiability(amount *uint256.Int) {
	a.Liability = new(uint256.Int).Add(a.Liability, amount)
}
