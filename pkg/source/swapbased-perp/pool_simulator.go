package swapbasedperp

import (
	"maps"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type Gas struct {
	Swap int64
}

type PoolSimulator struct {
	pool.Sim

	vault      *Vault
	vaultUtils *VaultUtils
	gas        Gas
}

var _ = pool.RegisterFactory0(DexTypeSwapBasedPerp, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:        sim,
		vault:      extra.Vault,
		vaultUtils: NewVaultUtils(extra.Vault),
		gas:        DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	amountOutAfterFees, feeAmount, err := p.getAmountOut(tokenAmountIn.Token, tokenOut, &tokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: amountOutAfterFees},
		SwapInfo:       SwapInfo{Fee: feeAmount},
		Gas:            p.gas.Swap,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	vault := *p.vault
	vault.USDBAmounts = maps.Clone(p.vault.USDBAmounts)
	vault.PoolAmounts = maps.Clone(p.vault.PoolAmounts)
	cloned.vault = &vault
	cloned.vaultUtils = NewVaultUtils(&vault)
	return &cloned
}

// UpdateState update UsdbAmount only
// https://github.com/gmx-io/gmx-contracts/blob/787d767e033c411f6d083f2725fb54b7fa956f7e/contracts/core/Vault.sol#L547-L548
func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	swapInfo, _ := params.SwapInfo.(SwapInfo)
	priceIn, err := p.vault.GetMinPrice(input.Token)
	if err != nil {
		return
	}

	var usdb uint256.Int
	if _, overflow := usdb.MulOverflow(&input.Amount, priceIn); overflow {
		return
	}
	usdbAmount := p.vault.AdjustForDecimals(usdb.Div(&usdb, PricePrecision), input.Token, p.vault.USDB.Address)

	p.vault.IncreaseUSDBAmount(input.Token, usdbAmount)
	p.vault.DecreaseUSDBAmount(output.Token, usdbAmount)
	p.vault.IncreasePoolAmount(input.Token, &input.Amount)
	p.vault.DecreasePoolAmount(output.Token, usdb.Add(&output.Amount, &swapInfo.Fee))
}

func (p *PoolSimulator) CanSwapFrom(address string) []string { return p.CanSwapTo(address) }

func (p *PoolSimulator) CanSwapTo(address string) []string {
	// With swaps disabled, the vault lists no tokens: every swap fails with ErrVaultSwapsNotEnabled.
	if !p.vault.IsSwapEnabled {
		return nil
	}

	whitelistedTokens := p.vault.WhitelistedTokens

	isTokenExists := false
	for _, token := range whitelistedTokens {
		if strings.EqualFold(token, address) {
			isTokenExists = true
			break
		}
	}

	if !isTokenExists {
		return nil
	}

	swappableTokens := make([]string, 0, len(whitelistedTokens)-1)
	for _, token := range whitelistedTokens {
		tokenAddress := token

		if address == tokenAddress {
			continue
		}

		swappableTokens = append(swappableTokens, tokenAddress)
	}

	return swappableTokens
}

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}

// getAmountOut returns amountOutAfterFees, feeAmount and error
func (p *PoolSimulator) getAmountOut(tokenIn string, tokenOut string, amountIn *uint256.Int) (
	amountOutAfterFees, feeAmount uint256.Int, err error) {
	if !p.vault.IsSwapEnabled {
		err = ErrVaultSwapsNotEnabled
		return
	}

	priceIn, err := p.vault.GetMinPrice(tokenIn)
	if err != nil {
		return
	}

	priceOut, err := p.vault.GetMaxPrice(tokenOut)
	if err != nil {
		return
	}
	if priceOut.IsZero() {
		err = ErrVaultPriceFeedInvalidPrice
		return
	}
	if p.vault.HasDynamicFees && !p.vault.USDB.TotalSupply.IsZero() && p.vault.TotalTokenWeights.IsZero() {
		err = ErrVaultInvalidTokenWeights
		return
	}

	var product, usdb uint256.Int
	if _, overflow := product.MulOverflow(amountIn, priceIn); overflow {
		err = ErrVaultPoolAmountExceeded
		return
	}
	usdbAmount := p.vault.AdjustForDecimals(usdb.Div(&product, PricePrecision), tokenIn, p.vault.USDB.Address)
	amountOut := p.vault.AdjustForDecimals(product.Div(&product, priceOut), tokenIn, tokenOut)

	// in smart contract, this validation is implemented inside _increaseUsdbAmount method
	if err = p.validateMaxUsdbExceed(tokenIn, usdbAmount); err != nil {
		return
	}

	// in smart contract, this validation is implemented inside _decreasePoolAmount method
	if err = p.validateMinPoolAmount(tokenOut, amountOut); err != nil {
		return
	}

	// in smart contract, this validation is implemented inside _validateBufferAmount method
	if err = p.validateBufferAmount(tokenOut, amountOut); err != nil {
		return
	}

	feeBasisPoints := p.vaultUtils.GetSwapFeeBasisPoints(tokenIn, tokenOut, usdbAmount)
	// amountOut is at most the pool amount, so the product fits
	amountOutAfterFees.Mul(amountOut, subBps(feeBasisPoints))
	amountOutAfterFees.Div(&amountOutAfterFees, BasisPointsDivisor)
	feeAmount.Sub(amountOut, &amountOutAfterFees)

	return
}

func (p *PoolSimulator) validateMaxUsdbExceed(token string, amount *uint256.Int) error {
	currentUsdbAmount := p.vault.USDBAmounts[token]
	newUsdbAmount, overflow := new(uint256.Int).AddOverflow(currentUsdbAmount, amount)

	maxUsdbAmount := p.vault.MaxUSDBAmounts[token]

	if maxUsdbAmount.IsZero() {
		return nil
	}

	if !overflow && newUsdbAmount.Lt(maxUsdbAmount) {
		return nil
	}

	return ErrVaultMaxUsdbExceeded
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

// validateBufferAmount runs after validateMinPoolAmount, so the subtraction does not wrap.
func (p *PoolSimulator) validateBufferAmount(token string, amount *uint256.Int) error {
	currentPoolAmount := p.vault.PoolAmounts[token]
	var newPoolAmount uint256.Int
	newPoolAmount.Sub(currentPoolAmount, amount)

	bufferAmount := p.vault.BufferAmounts[token]

	if newPoolAmount.Lt(bufferAmount) {
		return ErrVaultPoolAmountLessThanBufferAmount
	}

	return nil
}

func (p *PoolSimulator) AfterMsgpackUnmarshal() error {
	if p.vaultUtils != nil {
		p.vaultUtils.vault = p.vault
	}
	return nil
}
