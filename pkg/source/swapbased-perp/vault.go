package swapbasedperp

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/ethereum/go-ethereum/common"
)

type Vault struct {
	HasDynamicFees           bool         `json:"hasDynamicFees"`
	IncludeAmmPrice          bool         `json:"includeAmmPrice"`
	IsSwapEnabled            bool         `json:"isSwapEnabled"`
	StableSwapFeeBasisPoints *uint256.Int `json:"stableSwapFeeBasisPoints"`
	StableTaxBasisPoints     *uint256.Int `json:"stableTaxBasisPoints"`
	SwapFeeBasisPoints       *uint256.Int `json:"swapFeeBasisPoints"`
	TaxBasisPoints           *uint256.Int `json:"taxBasisPoints"`
	TotalTokenWeights        *uint256.Int `json:"totalTokenWeights"`

	WhitelistedTokens []string                `json:"whitelistedTokens"`
	PoolAmounts       map[string]*uint256.Int `json:"poolAmounts"`
	BufferAmounts     map[string]*uint256.Int `json:"bufferAmounts"`
	ReservedAmounts   map[string]*uint256.Int `json:"reservedAmounts"`
	TokenDecimals     map[string]*uint256.Int `json:"tokenDecimals"`
	StableTokens      map[string]bool         `json:"stableTokens"`
	USDBAmounts       map[string]*uint256.Int `json:"usdbAmounts"`
	MaxUSDBAmounts    map[string]*uint256.Int `json:"maxUsdbAmounts"`
	TokenWeights      map[string]*uint256.Int `json:"tokenWeights"`

	PriceFeedAddress common.Address  `json:"-"`
	PriceFeed        *VaultPriceFeed `json:"priceFeed"`

	USDBAddress common.Address `json:"-"`
	USDB        *USDB          `json:"usdb"`

	WhitelistedTokensCount *uint256.Int `json:"-"`

	UseSwapPricing bool // not used, always false for now
}

func NewVault() *Vault {
	return &Vault{
		PoolAmounts:     make(map[string]*uint256.Int),
		BufferAmounts:   make(map[string]*uint256.Int),
		ReservedAmounts: make(map[string]*uint256.Int),
		TokenDecimals:   make(map[string]*uint256.Int),
		StableTokens:    make(map[string]bool),
		USDBAmounts:     make(map[string]*uint256.Int),
		MaxUSDBAmounts:  make(map[string]*uint256.Int),
		TokenWeights:    make(map[string]*uint256.Int),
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
	vaultMethodUSDB                     = "usdb"
	vaultMethodWhitelistedTokenCount    = "whitelistedTokenCount"

	vaultMethodAllWhitelistedTokens = "allWhitelistedTokens"

	vaultMethodPoolAmounts     = "poolAmounts"
	vaultMethodBufferAmounts   = "bufferAmounts"
	vaultMethodReservedAmounts = "reservedAmounts"
	vaultMethodTokenDecimals   = "tokenDecimals"
	vaultMethodStableTokens    = "stableTokens"
	vaultMethodUSDBAmounts     = "usdbAmounts"
	vaultMethodMaxUSDBAmounts  = "maxUsdbAmounts"
	vaultMethodTokenWeights    = "tokenWeights"
)

func (v *Vault) GetMinPrice(token string) (*uint256.Int, error) {
	return v.PriceFeed.GetPrice(token, false, v.IncludeAmmPrice, v.UseSwapPricing)
}

func (v *Vault) GetMaxPrice(token string) (*uint256.Int, error) {
	return v.PriceFeed.GetPrice(token, true, v.IncludeAmmPrice, v.UseSwapPricing)
}

func (v *Vault) GetTargetUSDBAmount(token string) *uint256.Int {
	supply := v.USDB.TotalSupply

	if supply.IsZero() {
		return big256.U0
	}

	weight := v.TokenWeights[token]

	target := new(uint256.Int).Mul(weight, supply)
	return target.Div(target, v.TotalTokenWeights)
}

// AdjustForDecimals returns amount * 10^decimals(tokenMul) / 10^decimals(tokenDiv), saturating at the uint256 max.
func (v *Vault) AdjustForDecimals(amount *uint256.Int, tokenDiv string, tokenMul string) *uint256.Int {
	var decimalsDiv *uint256.Int
	if tokenDiv == v.USDB.Address {
		decimalsDiv = USDBDecimals
	} else {
		decimalsDiv = v.TokenDecimals[tokenDiv]
	}

	var decimalsMul *uint256.Int
	if tokenMul == v.USDB.Address {
		decimalsMul = USDBDecimals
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

func (v *Vault) IncreaseUSDBAmount(token string, amount *uint256.Int) {
	v.USDBAmounts[token] = new(uint256.Int).Add(v.USDBAmounts[token], amount)
}

func (v *Vault) DecreaseUSDBAmount(token string, amount *uint256.Int) {
	currentUSDBAmount := v.USDBAmounts[token]

	if currentUSDBAmount.Lt(amount) {
		v.USDBAmounts[token] = new(uint256.Int)
		return
	}

	v.USDBAmounts[token] = new(uint256.Int).Sub(v.USDBAmounts[token], amount)
}

func (v *Vault) IncreasePoolAmount(token string, amount *uint256.Int) {
	v.PoolAmounts[token] = new(uint256.Int).Add(v.PoolAmounts[token], amount)
}

func (v *Vault) DecreasePoolAmount(token string, amount *uint256.Int) {
	next, underflow := new(uint256.Int).SubOverflow(v.PoolAmounts[token], amount)
	if underflow {
		next.Clear()
	}
	v.PoolAmounts[token] = next
}
