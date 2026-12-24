package gmxglp

import (
	"github.com/holiman/uint256"
)

type StrategyBltStaker struct {
	Address              string
	EstimatedTotalAssets *uint256.Int `json:"estimatedTotalAssets"`
}

func NewStrategyBltStaker(address string, estimatedTotalAssets *uint256.Int) *StrategyBltStaker {
	return &StrategyBltStaker{
		Address:              address,
		EstimatedTotalAssets: estimatedTotalAssets,
	}
}

func (s *StrategyBltStaker) Withdraw(amountNeeded *uint256.Int) (*uint256.Int, *uint256.Int) {
	return s.liquidatePosition(amountNeeded)
}

func (s *StrategyBltStaker) liquidatePosition(amountNeeded *uint256.Int) (*uint256.Int, *uint256.Int) {
	wantBal := new(uint256.Int).Set(s.EstimatedTotalAssets)
	if amountNeeded.Gt(wantBal) {
		withdrawBal := new(uint256.Int).Set(s.EstimatedTotalAssets)
		liquidatedAmount := new(uint256.Int).Set(amountNeeded)
		if liquidatedAmount.Lt(withdrawBal) {
			liquidatedAmount = new(uint256.Int).Set(withdrawBal)
		}
		loss := new(uint256.Int).Sub(amountNeeded, liquidatedAmount)
		return liquidatedAmount, loss
	}

	return amountNeeded, new(uint256.Int)
}
