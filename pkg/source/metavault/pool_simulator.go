package metavault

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

	vault      *Vault
	vaultUtils *VaultUtils
	gas        Gas
}

var _ = pool.RegisterFactory0(DexTypeMetavault, NewPoolSimulator)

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
	amountOutAfterFees, feeAmount, creditedIn, usdmAmount, err := p.getAmountOut(tokenAmountIn.Token, tokenOut,
		&tokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOutAfterFees},
		Gas:            p.gas.Swap,
		SwapInfo:       SwapInfo{CreditedAmountIn: *creditedIn, UsdmAmount: *usdmAmount, Fee: *feeAmount},
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	vault := *p.vault
	vault.USDMAmounts = maps.Clone(p.vault.USDMAmounts)
	vault.PoolAmounts = maps.Clone(p.vault.PoolAmounts)
	vault.TokenBalances = maps.Clone(p.vault.TokenBalances)
	vault.RealBalances = maps.Clone(p.vault.RealBalances)
	cloned.vault = &vault
	cloned.vaultUtils = NewVaultUtils(&vault) // vaultUtils reads the vault: it must read the cloned one
	return &cloned
}

// UpdateState mirrors the state swap leaves behind:
// https://github.com/gmx-io/gmx-contracts/blob/787d767e033c411f6d083f2725fb54b7fa956f7e/contracts/core/Vault.sol#L547-L548
// usdmAmounts and poolAmounts move by the credited amount in (not the sent one) and, when the real balances are
// known, tokenBalances and the real balances follow the transfers (_transferIn / _transferOut). The credited amount
// the USDM amount and the fee come from the SwapInfo of CalcAmountOut, computed from the state before this update, as the
// quote was; without a usable SwapInfo they are computed from the current state, which is the same state when the
// pool was not updated in between. feeReserves is not tracked: no swap pricing or validation reads it.
func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	creditedIn, usdmAmount, fee, ok := p.swapAmountsFrom(params.SwapInfo)
	if !ok {
		var err error
		if _, fee, creditedIn, usdmAmount, err = p.getAmountOut(input.Token, output.Token, &input.Amount); err != nil {
			return
		}
	}

	p.vault.IncreaseUSDMAmount(input.Token, usdmAmount)
	p.vault.DecreaseUSDMAmount(output.Token, usdmAmount)
	p.vault.IncreasePoolAmount(input.Token, creditedIn)
	p.vault.DecreasePoolAmount(output.Token, new(uint256.Int).Add(&output.Amount, fee))
	p.vault.SyncBalancesAfterSwap(input.Token, &input.Amount, output.Token, &output.Amount)
}

// swapAmountsFrom reads the amounts from the SwapInfo of CalcAmountOut. ok is false when swapInfo is missing or is not
// the SwapInfo of this pool. The returned values point into a copy, so the state does not share them with the SwapInfo.
func (p *PoolSimulator) swapAmountsFrom(swapInfo any) (creditedIn, usdmAmount, fee *uint256.Int, ok bool) {
	info, ok := swapInfo.(SwapInfo)
	if !ok {
		return nil, nil, nil, false
	}
	return &info.CreditedAmountIn, &info.UsdmAmount, &info.Fee, true
}

// swapAmounts computes what swap does first: the amount credited for the amount sent, the min price of the token in
// and the value of the credited amount in USDM at that price.
func (p *PoolSimulator) swapAmounts(tokenIn string, sent *uint256.Int) (creditedIn, priceIn, usdmAmount *uint256.Int, err error) {
	// in smart contract: amountIn = _transferIn(tokenIn); require(amountIn > 0, 27)
	if creditedIn, err = p.vault.CreditedAmountIn(tokenIn, sent); err != nil {
		return nil, nil, nil, err
	}
	if priceIn, err = p.vault.GetMinPrice(tokenIn); err != nil {
		return nil, nil, nil, err
	}
	usdmAmount, overflow := new(uint256.Int).MulOverflow(creditedIn, priceIn)
	if overflow {
		return nil, nil, nil, ErrVaultPoolAmountExceeded
	}
	usdmAmount.Div(usdmAmount, PricePrecision)
	usdmAmount = p.vault.AdjustForDecimals(usdmAmount, tokenIn, p.vault.USDM.Address)
	return creditedIn, priceIn, usdmAmount, nil
}

func (p *PoolSimulator) CanSwapFrom(address string) []string {
	return p.CanSwapTo(address)
}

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

// getAmountOut returns amountOutAfterFees, feeAmount, the credited amount in, its USDM amount and error. It follows
// Vault.swap step by step; amountIn is the amount the router sent to the vault, and the vault works with the credited
// amount (see Vault.CreditedAmountIn).
func (p *PoolSimulator) getAmountOut(tokenIn string, tokenOut string, amountIn *uint256.Int) (
	*uint256.Int, *uint256.Int, *uint256.Int, *uint256.Int, error) {
	if !p.vault.IsSwapEnabled {
		return nil, nil, nil, nil, ErrVaultSwapsNotEnabled
	}

	creditedIn, priceIn, usdmAmount, err := p.swapAmounts(tokenIn, amountIn)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	priceOut, err := p.vault.GetMaxPrice(tokenOut)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	if priceOut.IsZero() {
		return nil, nil, nil, nil, ErrVaultPriceFeedInvalidPrice
	}
	if p.vault.HasDynamicFees && !p.vault.USDM.TotalSupply.IsZero() && p.vault.TotalTokenWeights.IsZero() {
		return nil, nil, nil, nil, ErrVaultInvalidTokenWeights
	}

	// creditedIn * priceIn fits: swapAmounts checked it
	amountOut := new(uint256.Int).Mul(creditedIn, priceIn)
	amountOut = p.vault.AdjustForDecimals(amountOut.Div(amountOut, priceOut), tokenIn, tokenOut)

	// an amountOut too large for this product exceeds the pool amount, so it fails below
	feeBasisPoints := p.vaultUtils.GetSwapFeeBasisPoints(tokenIn, tokenOut, usdmAmount)
	amountOutAfterFees := new(uint256.Int).Mul(amountOut, subBps(feeBasisPoints))
	amountOutAfterFees.Div(amountOutAfterFees, BasisPointsDivisor)

	if err = p.validateMaxUsdmExceed(tokenIn, usdmAmount); err != nil {
		return nil, nil, nil, nil, err
	}

	// in smart contract, this validation is implemented inside _increasePoolAmount method (code 49)
	if err = p.validatePoolAmountWithinBalance(tokenIn, creditedIn, amountIn); err != nil {
		return nil, nil, nil, nil, err
	}

	// in smart contract, this validation is implemented inside _decreasePoolAmount method
	if err = p.validateMinPoolAmount(tokenOut, amountOut); err != nil {
		return nil, nil, nil, nil, err
	}

	// in smart contract, this validation is implemented inside _validateBufferAmount method
	if err = p.validateBufferAmount(tokenOut, amountOut); err != nil {
		return nil, nil, nil, nil, err
	}

	// in smart contract, this is the ERC20 transfer out of amountOutAfterFees (_transferOut), the fee stays in the vault
	if realOut := p.vault.RealBalances[tokenOut]; realOut != nil && realOut.Lt(amountOutAfterFees) {
		return nil, nil, nil, nil, ErrInsufficientRealBalance
	}

	feeAmount := new(uint256.Int).Sub(amountOut, amountOutAfterFees)

	return amountOutAfterFees, feeAmount, creditedIn, usdmAmount, nil
}

// validatePoolAmountWithinBalance mirrors _increasePoolAmount: poolAmounts[token] + credited <= balanceOf(vault),
// where balanceOf(vault) is the real balance before the swap plus the amount sent. Skipped when the real balance is
// unknown.
func (p *PoolSimulator) validatePoolAmountWithinBalance(token string, credited, sent *uint256.Int) error {
	realBalance := p.vault.RealBalances[token]
	if realBalance == nil {
		return nil
	}
	newPoolAmount := new(uint256.Int).Add(p.vault.PoolAmounts[token], credited)
	if newPoolAmount.Gt(new(uint256.Int).Add(realBalance, sent)) {
		return ErrVaultPoolAmountExceedsBalance
	}
	return nil
}

func (p *PoolSimulator) validateMaxUsdmExceed(token string, amount *uint256.Int) error {
	currentUsdmAmount := p.vault.USDMAmounts[token]
	newUsdmAmount, overflow := new(uint256.Int).AddOverflow(currentUsdmAmount, amount)

	maxUsdmAmount := p.vault.MaxUSDMAmounts[token]

	if maxUsdmAmount.IsZero() {
		return nil
	}

	// _increaseUsdmAmount: _validate(usdmAmounts[_token] <= maxUsdmAmount, 51), so reaching the cap is allowed.
	if !overflow && !newUsdmAmount.Gt(maxUsdmAmount) {
		return nil
	}

	return ErrVaultMaxUsdmExceeded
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
	if p.vaultUtils != nil {
		p.vaultUtils.vault = p.vault
	}
	return nil
}
