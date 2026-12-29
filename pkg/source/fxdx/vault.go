package fxdx

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/ethereum/go-ethereum/common"
)

type Vault struct {
	IncludeAmmPrice   bool         `json:"includeAmmPrice"`
	IsSwapEnabled     bool         `json:"isSwapEnabled"`
	TotalTokenWeights *uint256.Int `json:"totalTokenWeights"`

	WhitelistedTokens      []string     `json:"whitelistedTokens"`
	WhitelistedTokensCount *uint256.Int `json:"-"`

	PoolAmounts     map[string]*uint256.Int `json:"poolAmounts"`
	BufferAmounts   map[string]*uint256.Int `json:"bufferAmounts"`
	ReservedAmounts map[string]*uint256.Int `json:"reservedAmounts"`
	TokenDecimals   map[string]*uint256.Int `json:"tokenDecimals"`
	StableTokens    map[string]bool         `json:"stableTokens"`
	USDFAmounts     map[string]*uint256.Int `json:"usdfAmounts"`
	MaxUSDFAmounts  map[string]*uint256.Int `json:"maxUsdfAmounts"`
	TokenWeights    map[string]*uint256.Int `json:"tokenWeights"`

	// TokenBalances is the vault's own record of its balance, used by _transferIn; Balances is the real ERC20 balance
	// paid out by _transferOut. They differ once tokens leave the vault outside of swap, e.g. through upgradeVault.
	TokenBalances map[string]*uint256.Int `json:"tokenBalances"`
	Balances      map[string]*uint256.Int `json:"balances"`

	PriceFeedAddress common.Address  `json:"-"`
	PriceFeed        *VaultPriceFeed `json:"priceFeed"`

	USDFAddress common.Address `json:"-"`
	USDF        *USDF          `json:"usdf"`

	UseSwapPricing bool `json:"useSwapPricing"` // not used, always false for now

	FeeUtils common.Address `json:"-"`
}

func NewVault() *Vault {
	return &Vault{
		PoolAmounts:     make(map[string]*uint256.Int),
		BufferAmounts:   make(map[string]*uint256.Int),
		ReservedAmounts: make(map[string]*uint256.Int),
		TokenDecimals:   make(map[string]*uint256.Int),
		StableTokens:    make(map[string]bool),
		USDFAmounts:     make(map[string]*uint256.Int),
		MaxUSDFAmounts:  make(map[string]*uint256.Int),
		TokenWeights:    make(map[string]*uint256.Int),
		TokenBalances:   make(map[string]*uint256.Int),
		Balances:        make(map[string]*uint256.Int),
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

func (v *Vault) GetMinPrice(token string) (*uint256.Int, error) {
	return v.PriceFeed.GetPrice(token, false, v.IncludeAmmPrice, v.UseSwapPricing)
}

func (v *Vault) GetMaxPrice(token string) (*uint256.Int, error) {
	return v.PriceFeed.GetPrice(token, true, v.IncludeAmmPrice, v.UseSwapPricing)
}

// AdjustForDecimals returns amount * 10^decimals(tokenMul) / 10^decimals(tokenDiv), saturating at the uint256 max.
func (v *Vault) AdjustForDecimals(amount *uint256.Int, tokenDiv string, tokenMul string) *uint256.Int {
	var decimalsDiv *uint256.Int
	if tokenDiv == v.USDF.Address {
		decimalsDiv = USDFDecimals
	} else {
		decimalsDiv = v.TokenDecimals[tokenDiv]
	}

	var decimalsMul *uint256.Int
	if tokenMul == v.USDF.Address {
		decimalsMul = USDFDecimals
	} else {
		decimalsMul = v.TokenDecimals[tokenMul]
	}

	res, overflow := new(uint256.Int).MulDivOverflow(amount,
		big256.TenPow(decimalsMul.Uint64()), big256.TenPow(decimalsDiv.Uint64()))
	if overflow {
		res.SetAllOne()
	}
	return res
}

func (v *Vault) GetTargetUSDFAmount(token string) *uint256.Int {
	supply := v.USDF.TotalSupply

	if supply.IsZero() {
		return big256.U0
	}

	weight := v.TokenWeights[token]

	target := new(uint256.Int).Mul(weight, supply)
	return target.Div(target, v.TotalTokenWeights)
}

// hasBalances reports whether both balances are known for the token. Pool state stored before these fields existed,
// or a failed balanceOf read, leaves them nil; the simulator must then behave as it did without them.
func (v *Vault) hasBalances(token string) bool {
	return v.TokenBalances[token] != nil && v.Balances[token] != nil
}

// TransferInAmount returns the amount the vault's _transferIn credits for amount sent to it: the balance growth over
// the vault's own record, tokenBalances.
func (v *Vault) TransferInAmount(token string, amount *uint256.Int) (*uint256.Int, error) {
	if !v.hasBalances(token) {
		return amount, nil
	}

	nextBalance := new(uint256.Int).Add(v.Balances[token], amount)

	switch nextBalance.Cmp(v.TokenBalances[token]) {
	case -1:
		return nil, ErrVaultTransferInUnderflow
	case 0:
		return nil, ErrVaultInvalidAmountIn
	}

	return new(uint256.Int).Sub(nextBalance, v.TokenBalances[token]), nil
}

// TransferIn records amount received by the vault and returns the amount its _transferIn credits.
func (v *Vault) TransferIn(token string, amount *uint256.Int) (*uint256.Int, error) {
	amountIn, err := v.TransferInAmount(token, amount)
	if err != nil || !v.hasBalances(token) {
		return amountIn, err
	}

	v.Balances[token] = new(uint256.Int).Add(v.Balances[token], amount)
	v.TokenBalances[token] = v.Balances[token]

	return amountIn, nil
}

// TransferOut records amount paid out by the vault's _transferOut, which re-syncs tokenBalances to the real balance.
func (v *Vault) TransferOut(token string, amount *uint256.Int) {
	if !v.hasBalances(token) {
		return
	}

	balance, underflow := new(uint256.Int).SubOverflow(v.Balances[token], amount)
	if underflow {
		balance.Clear()
	}
	v.Balances[token] = balance
	v.TokenBalances[token] = v.Balances[token]
}

func (v *Vault) IncreaseUSDFAmount(token string, amount *uint256.Int) {
	v.USDFAmounts[token] = new(uint256.Int).Add(v.USDFAmounts[token], amount)
}

func (v *Vault) DecreaseUSDFAmount(token string, amount *uint256.Int) {
	currentUSDFAmount := v.USDFAmounts[token]

	if currentUSDFAmount.Lt(amount) {
		v.USDFAmounts[token] = new(uint256.Int)
		return
	}

	v.USDFAmounts[token] = new(uint256.Int).Sub(v.USDFAmounts[token], amount)
}

func (v *Vault) IncreasePoolAmount(token string, amount *uint256.Int) {
	v.PoolAmounts[token] = new(uint256.Int).Add(v.PoolAmounts[token], amount)
}

// DecreasePoolAmount floors at zero: a swap that passed CalcAmtOut never takes more than the pool holds.
func (v *Vault) DecreasePoolAmount(token string, amount *uint256.Int) {
	poolAmount, underflow := new(uint256.Int).SubOverflow(v.PoolAmounts[token], amount)
	if underflow {
		poolAmount.Clear()
	}
	v.PoolAmounts[token] = poolAmount
}
