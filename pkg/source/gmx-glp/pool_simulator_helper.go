package gmxglp

import "github.com/holiman/uint256"

func (p *PoolSimulator) validateMaxUsdgExceed(token string, amount *uint256.Int) error {
	currentUsdgAmount := p.vault.USDGAmounts[token]
	newUsdgAmount, overflow := new(uint256.Int).AddOverflow(currentUsdgAmount, amount)

	maxUsdgAmount := p.vault.MaxUSDGAmounts[token]

	if maxUsdgAmount.IsZero() {
		return nil
	}

	if !overflow && newUsdgAmount.Lt(maxUsdgAmount) {
		return nil
	}

	return ErrVaultMaxUsdgExceeded
}

func (p *PoolSimulator) validateMinPoolAmount(token string, amount *uint256.Int) error {
	currentPoolAmount := p.vault.PoolAmounts[token]

	if currentPoolAmount.Lt(amount) {
		return ErrVaultPoolAmountExceeded
	}

	var newPoolAmount uint256.Int
	newPoolAmount.Sub(currentPoolAmount, amount)
	reservedAmount := p.vault.ReservedAmounts[token]

	if reservedAmount.Gt(&newPoolAmount) {
		return ErrVaultReserveExceedsPool
	}

	return nil
}
