package fxdx

import (
	"math/big"

	"github.com/KyberNetwork/blockchain-toolkit/integer"
	"github.com/ethereum/go-ethereum/common"
)

type Vault struct {
	IncludeAmmPrice   bool     `json:"includeAmmPrice"`
	IsSwapEnabled     bool     `json:"isSwapEnabled"`
	TotalTokenWeights *big.Int `json:"totalTokenWeights"`

	WhitelistedTokens      []string `json:"whitelistedTokens"`
	WhitelistedTokensCount *big.Int `json:"-"`

	PoolAmounts     map[string]*big.Int `json:"poolAmounts"`
	BufferAmounts   map[string]*big.Int `json:"bufferAmounts"`
	ReservedAmounts map[string]*big.Int `json:"reservedAmounts"`
	TokenDecimals   map[string]*big.Int `json:"tokenDecimals"`
	StableTokens    map[string]bool     `json:"stableTokens"`
	USDFAmounts     map[string]*big.Int `json:"usdfAmounts"`
	MaxUSDFAmounts  map[string]*big.Int `json:"maxUsdfAmounts"`
	TokenWeights    map[string]*big.Int `json:"tokenWeights"`

	// TokenBalances is the vault's own record of its balance, used by _transferIn; Balances is the real ERC20 balance
	// paid out by _transferOut. They differ once tokens leave the vault outside of swap, e.g. through upgradeVault.
	TokenBalances map[string]*big.Int `json:"tokenBalances"`
	Balances      map[string]*big.Int `json:"balances"`

	PriceFeedAddress common.Address  `json:"-"`
	PriceFeed        *VaultPriceFeed `json:"priceFeed"`

	USDFAddress common.Address `json:"-"`
	USDF        *USDF          `json:"usdf"`

	UseSwapPricing bool `json:"useSwapPricing"` // not used, always false for now

	FeeUtils common.Address `json:"-"`
}

func NewVault() *Vault {
	return &Vault{
		PoolAmounts:     make(map[string]*big.Int),
		BufferAmounts:   make(map[string]*big.Int),
		ReservedAmounts: make(map[string]*big.Int),
		TokenDecimals:   make(map[string]*big.Int),
		StableTokens:    make(map[string]bool),
		USDFAmounts:     make(map[string]*big.Int),
		MaxUSDFAmounts:  make(map[string]*big.Int),
		TokenWeights:    make(map[string]*big.Int),
		TokenBalances:   make(map[string]*big.Int),
		Balances:        make(map[string]*big.Int),
	}
}

const (
	vaultMethodHasDynamicFees           = "hasDynamicFees"
	vaultMethodIncludeAmmPrice          = "includeAmmPrice"
	vaultMethodIsSwapEnabled            = "isSwapEnabled"
	vaultMethodPriceFeed                = "priceFeed"
	vaultMethodStableSwapFeeBasisPoints = "stableSwapFeeBasisPoints"
	vaultMethodStableTaxBasisPoints     = "stableTaxBasisPoints"
	vaultMethodSwapFeeBasisPoints       = "swapFeeBasisPoints"
	vaultMethodTaxBasisPoints           = "taxBasisPoints"
	vaultMethodTotalTokenWeights        = "totalTokenWeights"
	vaultMethodUSDF                     = "usdf"
	vaultMethodWhitelistedTokenCount    = "whitelistedTokenCount"

	vaultMethodAllWhitelistedTokens = "allWhitelistedTokens"

	vaultMethodPoolAmounts     = "poolAmounts"
	vaultMethodBufferAmounts   = "bufferAmounts"
	vaultMethodReservedAmounts = "reservedAmounts"
	vaultMethodTokenDecimals   = "tokenDecimals"
	vaultMethodStableTokens    = "stableTokens"
	vaultMethodUSDFAmounts     = "usdfAmounts"
	vaultMethodMaxUSDFAmounts  = "maxUsdfAmounts"
	vaultMethodTokenWeights    = "tokenWeights"
	vaultMethodTokenBalances   = "tokenBalances"

	vaultMethodFeeUtils = "feeUtils"

	erc20MethodBalanceOf = "balanceOf"
)

func (v *Vault) GetMinPrice(token string) (*big.Int, error) {
	return v.PriceFeed.GetPrice(token, false, v.IncludeAmmPrice, v.UseSwapPricing)
}

func (v *Vault) GetMaxPrice(token string) (*big.Int, error) {
	return v.PriceFeed.GetPrice(token, true, v.IncludeAmmPrice, v.UseSwapPricing)
}

func (v *Vault) AdjustForDecimals(amount *big.Int, tokenDiv string, tokenMul string) *big.Int {
	var decimalsDiv *big.Int
	if tokenDiv == v.USDF.Address {
		decimalsDiv = USDFDecimals
	} else {
		decimalsDiv = v.TokenDecimals[tokenDiv]
	}

	var decimalsMul *big.Int
	if tokenMul == v.USDF.Address {
		decimalsMul = USDFDecimals
	} else {
		decimalsMul = v.TokenDecimals[tokenMul]
	}

	return new(big.Int).Div(
		new(big.Int).Mul(
			amount,
			new(big.Int).Exp(big.NewInt(10), decimalsMul, nil),
		),
		new(big.Int).Exp(big.NewInt(10), decimalsDiv, nil),
	)
}

func (v *Vault) GetTargetUSDFAmount(token string) *big.Int {
	supply := v.USDF.TotalSupply

	if supply.Cmp(integer.Zero()) == 0 {
		return integer.Zero()
	}

	weight := v.TokenWeights[token]

	return new(big.Int).Div(new(big.Int).Mul(weight, supply), v.TotalTokenWeights)
}

// hasBalances reports whether both balances are known for the token. Pool state stored before these fields existed,
// or a failed balanceOf read, leaves them nil; the simulator must then behave as it did without them.
func (v *Vault) hasBalances(token string) bool {
	return v.TokenBalances[token] != nil && v.Balances[token] != nil
}

// TransferInAmount returns the amount the vault's _transferIn credits for amount sent to it: the balance growth over
// the vault's own record, tokenBalances.
func (v *Vault) TransferInAmount(token string, amount *big.Int) (*big.Int, error) {
	if !v.hasBalances(token) {
		return amount, nil
	}

	nextBalance := new(big.Int).Add(v.Balances[token], amount)

	switch nextBalance.Cmp(v.TokenBalances[token]) {
	case -1:
		return nil, ErrVaultTransferInUnderflow
	case 0:
		return nil, ErrVaultInvalidAmountIn
	}

	return new(big.Int).Sub(nextBalance, v.TokenBalances[token]), nil
}

// TransferIn records amount received by the vault and returns the amount its _transferIn credits.
func (v *Vault) TransferIn(token string, amount *big.Int) (*big.Int, error) {
	amountIn, err := v.TransferInAmount(token, amount)
	if err != nil || !v.hasBalances(token) {
		return amountIn, err
	}

	v.Balances[token] = new(big.Int).Add(v.Balances[token], amount)
	v.TokenBalances[token] = v.Balances[token]

	return amountIn, nil
}

// TransferOut records amount paid out by the vault's _transferOut, which re-syncs tokenBalances to the real balance.
func (v *Vault) TransferOut(token string, amount *big.Int) {
	if !v.hasBalances(token) {
		return
	}

	v.Balances[token] = new(big.Int).Sub(v.Balances[token], amount)
	v.TokenBalances[token] = v.Balances[token]
}

func (v *Vault) IncreaseUSDFAmount(token string, amount *big.Int) {
	v.USDFAmounts[token] = new(big.Int).Add(v.USDFAmounts[token], amount)
}

func (v *Vault) DecreaseUSDFAmount(token string, amount *big.Int) {
	currentUSDFAmount := v.USDFAmounts[token]

	if currentUSDFAmount.Cmp(amount) < 0 {
		v.USDFAmounts[token] = integer.Zero()
		return
	}

	v.USDFAmounts[token] = new(big.Int).Sub(v.USDFAmounts[token], amount)
}

func (v *Vault) IncreasePoolAmount(token string, amount *big.Int) {
	v.PoolAmounts[token] = new(big.Int).Add(v.PoolAmounts[token], amount)
}

func (v *Vault) DecreasePoolAmount(token string, amount *big.Int) {
	v.PoolAmounts[token] = new(big.Int).Sub(v.PoolAmounts[token], amount)
}
