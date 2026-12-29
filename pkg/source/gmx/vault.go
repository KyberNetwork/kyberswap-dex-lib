package gmx

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type Vault struct {
	BlockNumber              *big.Int     `json:"-"`
	HasDynamicFees           bool         `json:"hasDynamicFees,omitempty"`
	IncludeAmmPrice          bool         `json:"includeAmmPrice,omitempty"`
	IsSwapEnabled            bool         `json:"isSwapEnabled,omitempty"`
	StableSwapFeeBasisPoints *uint256.Int `json:"stableSwapFeeBasisPoints,omitempty"`
	StableTaxBasisPoints     *uint256.Int `json:"stableTaxBasisPoints,omitempty"`
	SwapFeeBasisPoints       *uint256.Int `json:"swapFeeBasisPoints,omitempty"`
	TaxBasisPoints           *uint256.Int `json:"taxBasisPoints,omitempty"`
	TotalTokenWeights        *uint256.Int `json:"totalTokenWeights,omitempty"`

	WhitelistedTokens []string                `json:"whitelistedTokens,omitempty"`
	PoolAmounts       map[string]*uint256.Int `json:"poolAmounts,omitempty"`
	BufferAmounts     map[string]*uint256.Int `json:"bufferAmounts,omitempty"`
	ReservedAmounts   map[string]*uint256.Int `json:"reservedAmounts,omitempty"`
	TokenDecimals     map[string]*uint256.Int `json:"tokenDecimals,omitempty"`
	StableTokens      map[string]bool         `json:"stableTokens,omitempty"`
	USDGAmounts       map[string]*uint256.Int `json:"usdgAmounts,omitempty"`
	MaxUSDGAmounts    map[string]*uint256.Int `json:"maxUsdgAmounts,omitempty"`
	TokenWeights      map[string]*uint256.Int `json:"tokenWeights,omitempty"`

	PriceFeedAddress common.Address  `json:"-"`
	PriceFeed        *VaultPriceFeed `json:"priceFeed,omitempty"`

	USDGAddress common.Address `json:"-"`
	USDG        *USDG          `json:"usdg,omitempty"`

	WhitelistedTokensCount *uint256.Int `json:"-"`

	UseSwapPricing bool `json:"useSwapPricing,omitempty"` // not used, always false for now
}

func NewVault() *Vault {
	return &Vault{
		PoolAmounts:     make(map[string]*uint256.Int),
		BufferAmounts:   make(map[string]*uint256.Int),
		ReservedAmounts: make(map[string]*uint256.Int),
		TokenDecimals:   make(map[string]*uint256.Int),
		StableTokens:    make(map[string]bool),
		USDGAmounts:     make(map[string]*uint256.Int),
		MaxUSDGAmounts:  make(map[string]*uint256.Int),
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

	vaultMethodAllWhitelistedTokensLength = "allWhitelistedTokensLength"
	vaultMethodAllWhitelistedTokens       = "allWhitelistedTokens"
	vaultMethodWhitelistedTokens          = "whitelistedTokens"

	vaultMethodPoolAmounts     = "poolAmounts"
	vaultMethodBufferAmounts   = "bufferAmounts"
	vaultMethodReservedAmounts = "reservedAmounts"
	vaultMethodTokenDecimals   = "tokenDecimals"
	vaultMethodStableTokens    = "stableTokens"
	vaultMethodTokenWeights    = "tokenWeights"
)

func (v *Vault) GetMinPrice(token string) (*uint256.Int, error) {
	return v.PriceFeed.GetPrice(token, false, v.IncludeAmmPrice, v.UseSwapPricing)
}

func (v *Vault) GetMaxPrice(token string) (*uint256.Int, error) {
	return v.PriceFeed.GetPrice(token, true, v.IncludeAmmPrice, v.UseSwapPricing)
}

func (v *Vault) GetTargetUSDGAmount(token string) *uint256.Int {
	supply := v.USDG.TotalSupply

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
	if tokenDiv == v.USDG.Address {
		decimalsDiv = USDGDecimals
	} else {
		decimalsDiv = v.TokenDecimals[tokenDiv]
	}

	var decimalsMul *uint256.Int
	if tokenMul == v.USDG.Address {
		decimalsMul = USDGDecimals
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

func (v *Vault) IncreaseUSDGAmount(token string, amount *uint256.Int) {
	v.USDGAmounts[token] = new(uint256.Int).Add(v.USDGAmounts[token], amount)
}

func (v *Vault) DecreaseUSDGAmount(token string, amount *uint256.Int) {
	currentUSDGAmount := v.USDGAmounts[token]

	if currentUSDGAmount.Lt(amount) {
		v.USDGAmounts[token] = new(uint256.Int)
		return
	}

	v.USDGAmounts[token] = new(uint256.Int).Sub(v.USDGAmounts[token], amount)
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
