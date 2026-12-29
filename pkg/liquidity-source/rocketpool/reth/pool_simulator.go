package reth

import (
	"errors"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	ErrDepositDisabled                          = errors.New("deposits into Rocket Pool are currently disabled")
	ErrDepositLessThanMinimum                   = errors.New("the deposited amount is less than the minimum deposit size")
	ErrDepositMatchWithMinipoolsMoreThanMaximum = errors.New("the deposit pool size after depositing exceeds the maximum size")
	ErrDepositMoreThanMaximum                   = errors.New("the deposit pool size after depositing exceeds the maximum size")
	ErrZeroNetworkBalance                       = errors.New("cannot calculate rETH token amount while total network balance is zero")

	ErrInsufficientETHBalance = errors.New("insufficient ETH balance for exchange")
)

type PoolSimulator struct {
	pool.Sim

	// depositEnabled: RocketDAOProtocolSettingsDeposit.getDepositEnabled
	depositEnabled bool

	// minimumDeposit: RocketDAOProtocolSettingsDeposit.getMinimumDeposit
	minimumDeposit *uint256.Int

	// maximumDepositPoolSize: RocketDAOProtocolSettingsDeposit.getMaximumDepositPoolSize
	maximumDepositPoolSize *uint256.Int

	// assignDepositsEnabled: RocketDAOProtocolSettingsDeposit.getAssignDepositsEnabled
	assignDepositsEnabled bool

	// depositFee: RocketDAOProtocolSettingsDeposit.getDepositFee
	depositFee *uint256.Int

	// balance: RocketVault.balanceOf("rocketDepositPool")
	balance *uint256.Int

	// effectiveCapacity: RocketMinipoolQueue.getEffectiveCapacity
	effectiveCapacity *uint256.Int

	// totalETHBalance: RocketNetworkBalances.getTotalETHBalance
	totalETHBalance *uint256.Int

	// totalRETHSupply: RocketNetworkBalances.getTotalRETHSupply
	totalRETHSupply *uint256.Int

	// excessBalance: RocketDepositPool.getExcessBalance
	excessBalance *uint256.Int

	// rETHBalance: BalanceAt(RocketTokenRETH)
	rETHBalance *uint256.Int

	gas Gas
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:                    sim,
		depositEnabled:         extra.DepositEnabled,
		minimumDeposit:         extra.MinimumDeposit,
		maximumDepositPoolSize: extra.MaximumDepositPoolSize,
		assignDepositsEnabled:  extra.AssignDepositsEnabled,
		depositFee:             extra.DepositFee,
		balance:                extra.Balance,
		effectiveCapacity:      extra.EffectiveCapacity,
		totalETHBalance:        extra.TotalETHBalance,
		totalRETHSupply:        extra.TotalRETHSupply,
		excessBalance:          extra.ExcessBalance,
		rETHBalance:            extra.RETHBalance,
		gas:                    defaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if param.TokenAmountIn.Token == p.Info.Tokens[0] && param.TokenOut == p.Info.Tokens[1] {
		// ETH -> rETH
		return p.deposit(&param.TokenAmountIn.Amount)
	}

	// rETH -> ETH
	return p.burn(&param.TokenAmountIn.Amount)
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	return p
}

func (p *PoolSimulator) UpdateState(pool.UpdateStateParams) {}

func (p *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		BlockNumber: p.Info.BlockNumber,
		DAOSettings: RocketDAOProtocolSettingsDeposit,
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}

// deposit ETH and mint rETH
func (p *PoolSimulator) deposit(amount *uint256.Int) (*pool.CalcAmtOutResult, error) {
	if !p.depositEnabled {
		return nil, ErrDepositDisabled
	} else if amount.Lt(p.minimumDeposit) {
		return nil, ErrDepositLessThanMinimum
	}

	var capacityNeeded, maxCapacity uint256.Int
	if _, overflow := capacityNeeded.AddOverflow(p.balance, amount); overflow {
		return nil, number.ErrOverflow
	}
	if capacityNeeded.Gt(p.maximumDepositPoolSize) {
		if p.assignDepositsEnabled {
			if capacityNeeded.Gt(maxCapacity.Add(p.maximumDepositPoolSize, p.effectiveCapacity)) {
				return nil, ErrDepositMatchWithMinipoolsMoreThanMaximum
			}
		} else {
			return nil, ErrDepositMoreThanMaximum
		}
	}

	var depositFee, depositNet uint256.Int
	if _, overflow := depositFee.MulDivOverflow(amount, p.depositFee, big256.BONE); overflow {
		return nil, number.ErrOverflow
	}
	if _, underflow := depositNet.SubOverflow(amount, &depositFee); underflow {
		return nil, number.ErrUnderflow
	}

	if p.totalRETHSupply.IsZero() {
		return &pool.CalcAmtOutResult{
			TokenAmountOut: &pool.TokenAmt{Token: p.Info.Tokens[1], Amount: depositNet},
			Gas:            p.gas.Deposit,
		}, nil
	} else if p.totalETHBalance.IsZero() {
		return nil, ErrZeroNetworkBalance
	}

	var amountOut uint256.Int
	if _, overflow := amountOut.MulDivOverflow(&depositNet, p.totalRETHSupply, p.totalETHBalance); overflow {
		return nil, number.ErrOverflow
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: p.Info.Tokens[1], Amount: amountOut},
		Gas:            p.gas.Deposit,
	}, nil
}

// burn rETH and withdraw ETH
func (p *PoolSimulator) burn(amount *uint256.Int) (*pool.CalcAmtOutResult, error) {
	ethAmount, err := p.getEthValue(amount)
	if err != nil {
		return nil, err
	}
	var ethBalance uint256.Int
	if ethBalance.Add(p.excessBalance, p.rETHBalance).Lt(&ethAmount) {
		return nil, ErrInsufficientETHBalance
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: p.Info.Tokens[0], Amount: ethAmount},
		Gas:            p.gas.Burn,
	}, nil
}

func (p *PoolSimulator) getEthValue(rethAmount *uint256.Int) (ethAmount uint256.Int, err error) {
	if p.totalRETHSupply.IsZero() {
		return *rethAmount, nil
	}

	if _, overflow := ethAmount.MulDivOverflow(rethAmount, p.totalETHBalance, p.totalRETHSupply); overflow {
		err = number.ErrOverflow
	}
	return ethAmount, err
}
