package fxdx

import (
	"maps"
	"strings"

	"github.com/holiman/uint256"

	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type Gas struct {
	Swap int64
}

type PoolSimulator struct {
	pool.Sim

	vault    *Vault
	feeUtils *FeeUtilsV2
	gas      Gas
}

var _ = pool.RegisterFactory0(DexTypeFxdx, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	vault := extra.Vault
	feeUtils := extra.FeeUtils
	feeUtils.Vault = vault

	return &PoolSimulator{
		Sim:      sim,
		vault:    vault,
		feeUtils: feeUtils,
		gas:      DefaultGas,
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
	vault.USDFAmounts = maps.Clone(p.vault.USDFAmounts)
	vault.PoolAmounts = maps.Clone(p.vault.PoolAmounts)
	vault.TokenBalances = maps.Clone(p.vault.TokenBalances)
	vault.Balances = maps.Clone(p.vault.Balances)
	cloned.vault = &vault
	feeUtils := *p.feeUtils
	feeUtils.Vault = &vault // fees read usdfAmounts from the vault UpdateState writes
	cloned.feeUtils = &feeUtils
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	swapInfo, _ := params.SwapInfo.(SwapInfo)
	amountIn, err := p.vault.TransferIn(input.Token, &input.Amount)
	if err != nil {
		return
	}
	priceIn, err := p.vault.GetMinPrice(input.Token)
	if err != nil {
		return
	}

	var usdf uint256.Int
	if _, overflow := usdf.MulOverflow(amountIn, priceIn); overflow {
		return
	}
	usdfAmount := p.vault.AdjustForDecimals(usdf.Div(&usdf, PricePrecision), input.Token, p.vault.USDF.Address)

	p.vault.IncreaseUSDFAmount(input.Token, usdfAmount)
	p.vault.DecreaseUSDFAmount(output.Token, usdfAmount)
	p.vault.IncreasePoolAmount(input.Token, amountIn)
	p.vault.DecreasePoolAmount(output.Token, usdf.Add(&output.Amount, &swapInfo.Fee))
	p.vault.TransferOut(output.Token, &output.Amount)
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

func (p *PoolSimulator) getAmountOut(tokenIn string, tokenOut string, amountInSent *uint256.Int) (
	amountOutAfterFees, feeAmount uint256.Int, err error) {
	if !p.vault.IsSwapEnabled {
		err = ErrVaultSwapsNotEnabled
		return
	}

	// the vault credits the growth of tokenIn's balance over its own record, tokenBalances
	amountIn, err := p.vault.TransferInAmount(tokenIn, amountInSent)
	if err != nil {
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
	if p.feeUtils.HasDynamicFees && !p.vault.USDF.TotalSupply.IsZero() && p.vault.TotalTokenWeights.IsZero() {
		err = ErrVaultInvalidTokenWeights
		return
	}

	var product, usdf uint256.Int
	if _, overflow := product.MulOverflow(amountIn, priceIn); overflow {
		err = ErrVaultPoolAmountExceeded
		return
	}
	usdfAmount := p.vault.AdjustForDecimals(usdf.Div(&product, PricePrecision), tokenIn, p.vault.USDF.Address)
	amountOut := p.vault.AdjustForDecimals(product.Div(&product, priceOut), tokenIn, tokenOut)

	// in smart contract, this validation is implemented inside _increaseUsdfAmount method
	if err = p.validateMaxUsdfExceed(tokenIn, usdfAmount); err != nil {
		return
	}

	// in smart contract, this validation is implemented inside _increasePoolAmount method
	if err = p.validatePoolAmountWithinTokenBalance(tokenIn); err != nil {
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

	feeBasisPoints, err := p.feeUtils.GetSwapFeeBasisPoints(tokenIn, tokenOut, usdfAmount)
	if err != nil {
		return
	}
	// amountOut is at most the pool amount, so the product fits
	amountOutAfterFees.Mul(amountOut, subBps(feeBasisPoints))
	amountOutAfterFees.Div(&amountOutAfterFees, BasisPointsDivisor)
	feeAmount.Sub(amountOut, &amountOutAfterFees)

	if amountOutAfterFees.IsZero() {
		err = ErrAmountOutZero
		return
	}

	// _transferOut pays from the real token balance, not from poolAmounts
	if p.vault.hasBalances(tokenOut) && amountOutAfterFees.Gt(p.vault.Balances[tokenOut]) {
		err = ErrVaultInsufficientTokenBalance
	}

	return
}

func (p *PoolSimulator) validatePoolAmountWithinTokenBalance(token string) error {
	// the swap adds amountIn to both poolAmounts and the balance, so the check does not depend on the amount
	if p.vault.hasBalances(token) && p.vault.PoolAmounts[token].Gt(p.vault.TokenBalances[token]) {
		return ErrVaultInvalidIncrease
	}

	return nil
}

func (p *PoolSimulator) validateMaxUsdfExceed(token string, amount *uint256.Int) error {
	currentUsdfAmount := p.vault.USDFAmounts[token]
	newUsdfAmount, overflow := new(uint256.Int).AddOverflow(currentUsdfAmount, amount)

	maxUsdfAmount := p.vault.MaxUSDFAmounts[token]

	if maxUsdfAmount.IsZero() {
		return nil
	}

	if !overflow && !newUsdfAmount.Gt(maxUsdfAmount) {
		return nil
	}

	return ErrVaultMaxUsdfExceeded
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
	if p.feeUtils != nil {
		p.feeUtils.Vault = p.vault
	}
	return nil
}
