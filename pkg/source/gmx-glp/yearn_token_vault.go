package gmxglp

import (
	"fmt"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	MaxUint256             = big256.UMax
	DegradationCoefficient = big256.TenPow(18)
	MaxLoss                = big256.U1
)

type YearnStrategy struct {
	TotalDebt            *uint256.Int `json:"TotalDebt"`
	EstimatedTotalAssets *uint256.Int `json:"estimatedTotalAssets"`
}

func (y *YearnStrategy) Clone() *YearnStrategy {
	return &YearnStrategy{
		TotalDebt:            new(uint256.Int).Set(y.TotalDebt),
		EstimatedTotalAssets: new(uint256.Int).Set(y.EstimatedTotalAssets),
	}
}

type YearnTokenVault struct {
	Address                 string                    `json:"address"`
	TotalSupply             *uint256.Int              `json:"totalSupply"`
	TotalAsset              *uint256.Int              `json:"totalAsset"`
	LastReport              *uint256.Int              `json:"lastReport"`
	LockedProfitDegradation *uint256.Int              `json:"lockedProfitDegradation"`
	LockedProfit            *uint256.Int              `json:"lockedProfit"`
	DepositLimit            *uint256.Int              `json:"depositLimit"`
	TotalIdle               *uint256.Int              `json:"totalIdle"`
	YearnStrategyMap        map[string]*YearnStrategy `json:"yearnStrategyMap"`
	WithdrawalQueue         []string                  `json:"withdrawalQueue"`
}

func (y *YearnTokenVault) Merge(source *YearnTokenVault) {
	if source.TotalIdle != nil {
		y.TotalIdle.Set(source.TotalIdle)
	}
	for k, s := range source.YearnStrategyMap {
		y.YearnStrategyMap[k] = s.Clone()
	}
}

func (y *YearnTokenVault) GetStrategy(address string) (IStrategy, error) {
	strategy := y.YearnStrategyMap[address]
	switch address {
	case "0x321E9366a4Aaf40855713868710A306Ec665CA00":
		return NewStrategyBltStaker(address, strategy.EstimatedTotalAssets), nil
	}

	return nil, fmt.Errorf("not found strategy %v", address)
}

func (y *YearnTokenVault) Deposit(amount *uint256.Int) (*uint256.Int, error) {
	total, overflow := new(uint256.Int).AddOverflow(y.TotalAsset, amount)
	if overflow || total.Gt(y.DepositLimit) {
		return nil, ErrYearnTokenVaultDepositNotRespected
	}
	if amount.IsZero() {
		return nil, ErrYearnTokenVaultDepositNothing
	}
	if !y.TotalSupply.IsZero() && y.freeFund().IsZero() {
		return nil, ErrSafeMathDivZero
	}

	return y.issueSharesForAmount(amount), nil
}

func (y *YearnTokenVault) Withdraw(maxShares *uint256.Int, yModified *YearnTokenVault) (*uint256.Int, error) {
	shares := new(uint256.Int).Set(maxShares)
	if shares.IsZero() {
		return nil, ErrYearnTokenVaultWithdrawNothing
	}

	value := y.shareValue(shares)
	var vaultBalance *uint256.Int
	if yModified.TotalIdle != nil {
		vaultBalance = new(uint256.Int).Set(yModified.TotalIdle)
	} else {
		vaultBalance = new(uint256.Int).Set(y.TotalIdle)
	}

	if value.Gt(vaultBalance) {
		for _, strategy := range y.WithdrawalQueue {
			if !value.Gt(vaultBalance) {
				break
			}
			amountNeeded := new(uint256.Int).Sub(value, vaultBalance)
			var yStrategy *YearnStrategy
			if s, ok := yModified.YearnStrategyMap[strategy]; ok {
				yStrategy = s
			} else {
				yStrategy = y.YearnStrategyMap[strategy].Clone()
				if yModified.YearnStrategyMap == nil {
					yModified.YearnStrategyMap = make(map[string]*YearnStrategy)
				}
				yModified.YearnStrategyMap[strategy] = yStrategy
			}
			if amountNeeded.Lt(yStrategy.TotalDebt) {
				amountNeeded = new(uint256.Int).Set(yStrategy.TotalDebt)
			}
			if amountNeeded.IsZero() {
				continue
			}

			withdrawalStrategy, err := y.GetStrategy(strategy)
			if err != nil {
				return nil, err
			}

			amountFreed, loss := withdrawalStrategy.Withdraw(amountNeeded)

			// withdrawn: uint256 = self.token.balanceOf(self) - preBalance
			withdrawn := new(uint256.Int).Set(amountFreed)
			vaultBalance = new(uint256.Int).Add(vaultBalance, withdrawn)

			if !loss.IsZero() {
				value = new(uint256.Int).Set(loss)
			}
			// the strategy frees at least TotalDebt: floor at 0, which caps nothing on the next withdraw either
			totalDebt, underflow := new(uint256.Int).SubOverflow(yStrategy.TotalDebt, withdrawn)
			if underflow {
				totalDebt.Clear()
			}
			yStrategy.TotalDebt = totalDebt
		}

		yModified.TotalIdle = new(uint256.Int).Set(vaultBalance)
		if value.Gt(vaultBalance) {
			value = new(uint256.Int).Set(vaultBalance)
		}
	}

	return value, nil
}

func (y *YearnTokenVault) issueSharesForAmount(amount *uint256.Int) *uint256.Int {
	if !y.TotalSupply.IsZero() {
		return big256.MulDivDown(new(uint256.Int), amount, y.TotalSupply, y.freeFund())
	}

	return new(uint256.Int).Set(amount)
}

func (y *YearnTokenVault) freeFund() *uint256.Int {
	free, underflow := new(uint256.Int).SubOverflow(y.TotalAsset, y.calculateLockedProfit())
	if underflow {
		free.Clear()
	}
	return free
}

func (y *YearnTokenVault) calculateLockedProfit() *uint256.Int {
	blockTimestamp := uint256.NewInt(uint64(time.Now().Unix()))
	var elapsed, lockedFundsRatio uint256.Int
	_, beforeReport := elapsed.SubOverflow(blockTimestamp, y.LastReport)
	if beforeReport { // local clock behind the report: the locked part grows, rounded up
		lockedFundsRatio.Mul(elapsed.Neg(&elapsed), y.LockedProfitDegradation)
		extra := big256.MulDivUp(new(uint256.Int), &lockedFundsRatio, y.LockedProfit, DegradationCoefficient)
		return extra.Add(y.LockedProfit, extra)
	}
	lockedFundsRatio.Mul(&elapsed, y.LockedProfitDegradation)

	if lockedFundsRatio.Lt(DegradationCoefficient) {
		released := big256.MulDivDown(new(uint256.Int), &lockedFundsRatio, y.LockedProfit, DegradationCoefficient)
		return released.Sub(y.LockedProfit, released)
	}

	return new(uint256.Int)
}

func (y *YearnTokenVault) shareValue(shares *uint256.Int) *uint256.Int {
	if y.TotalSupply.IsZero() {
		return shares
	}

	return big256.MulDivDown(new(uint256.Int), shares, y.freeFund(), y.TotalSupply)
}
