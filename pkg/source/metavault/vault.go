package metavault

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/ethereum/go-ethereum/common"
)

type Vault struct {
	BlockNumber              *big.Int     `json:"-"`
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
	USDMAmounts       map[string]*uint256.Int `json:"usdmAmounts"`
	MaxUSDMAmounts    map[string]*uint256.Int `json:"maxUsdmAmounts"`
	TokenWeights      map[string]*uint256.Int `json:"tokenWeights"`

	// TokenBalances is the vault accounting of each token's balance (Vault.tokenBalances) and RealBalances is
	// the ERC20 balanceOf(vault), both read at the same block. A nil entry (or an extra saved before these
	// fields existed) means unknown and is never treated as drained.
	TokenBalances map[string]*uint256.Int `json:"tokenBalances,omitempty"`
	RealBalances  map[string]*uint256.Int `json:"realBalances,omitempty"`

	PriceFeedAddress common.Address  `json:"-"`
	PriceFeed        *VaultPriceFeed `json:"priceFeed"`

	USDMAddress common.Address `json:"-"`
	USDM        *USDM          `json:"usdm"`

	WhitelistedTokensCount *uint256.Int `json:"-"`

	UseSwapPricing bool // not used for now, always false
}

func NewVault() *Vault {
	return &Vault{
		PoolAmounts:     make(map[string]*uint256.Int),
		BufferAmounts:   make(map[string]*uint256.Int),
		ReservedAmounts: make(map[string]*uint256.Int),
		TokenDecimals:   make(map[string]*uint256.Int),
		StableTokens:    make(map[string]bool),
		USDMAmounts:     make(map[string]*uint256.Int),
		MaxUSDMAmounts:  make(map[string]*uint256.Int),
		TokenWeights:    make(map[string]*uint256.Int),
		TokenBalances:   make(map[string]*uint256.Int),
		RealBalances:    make(map[string]*uint256.Int),
	}
}

const (
	VaultMethodHasDynamicFees           = "hasDynamicFees"
	VaultMethodIsSwapEnabled            = "isSwapEnabled"
	VaultMethodPriceFeed                = "priceFeed"
	VaultMethodStableSwapFeeBasisPoints = "stableSwapFeeBasisPoints"
	VaultMethodStableTaxBasisPoints     = "stableTaxBasisPoints"
	VaultMethodSwapFeeBasisPoints       = "swapFeeBasisPoints"
	VaultMethodTaxBasisPoints           = "taxBasisPoints"
	VaultMethodTotalTokenWeights        = "totalTokenWeights"
	VaultMethodUSDM                     = "usdm"
	VaultMethodWhitelistedTokenCount    = "whitelistedTokenCount"

	VaultMethodAllWhitelistedTokens = "allWhitelistedTokens"

	VaultMethodPoolAmounts     = "poolAmounts"
	VaultMethodBufferAmounts   = "bufferAmounts"
	VaultMethodReservedAmounts = "reservedAmounts"
	VaultMethodTokenDecimals   = "tokenDecimals"
	VaultMethodStableTokens    = "stableTokens"
	VaultMethodUSDMAmounts     = "usdmAmounts"
	VaultMethodMaxUSDMAmounts  = "maxUsdmAmounts"
	VaultMethodTokenWeights    = "tokenWeights"
	VaultMethodTokenBalances   = "tokenBalances"

	ERC20MethodBalanceOf = "balanceOf"
)

func (v *Vault) GetMinPrice(token string) (*uint256.Int, error) {
	return v.PriceFeed.GetPrice(token, false, v.IncludeAmmPrice, v.UseSwapPricing)
}

func (v *Vault) GetMaxPrice(token string) (*uint256.Int, error) {
	return v.PriceFeed.GetPrice(token, true, v.IncludeAmmPrice, v.UseSwapPricing)
}

func (v *Vault) GetTargetUSDMAmount(token string) *uint256.Int {
	supply := v.USDM.TotalSupply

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
	if tokenDiv == v.USDM.Address {
		decimalsDiv = USDMDecimals
	} else {
		decimalsDiv = v.TokenDecimals[tokenDiv]
	}

	var decimalsMul *uint256.Int
	if tokenMul == v.USDM.Address {
		decimalsMul = USDMDecimals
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

func (v *Vault) IncreaseUSDMAmount(token string, amount *uint256.Int) {
	v.USDMAmounts[token] = new(uint256.Int).Add(v.USDMAmounts[token], amount)
}

func (v *Vault) DecreaseUSDMAmount(token string, amount *uint256.Int) {
	currentUSDMAmount := v.USDMAmounts[token]

	if currentUSDMAmount.Lt(amount) {
		v.USDMAmounts[token] = new(uint256.Int)
		return
	}

	v.USDMAmounts[token] = new(uint256.Int).Sub(v.USDMAmounts[token], amount)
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

// CreditedAmountIn mirrors Vault._transferIn (called by swap with the amount the router sent to the vault already
// in its balance):
//
//	nextBalance = balanceOf(vault); amountIn = nextBalance.sub(tokenBalances[token]); tokenBalances[token] = nextBalance
//
// so the vault credits the user with the sent amount plus the surplus of the real balance over its accounting
// (a donation), or minus the deficit. A deficit above the sent amount underflows (SafeMath) and a credit of 0 fails
// swap's `amountIn > 0` check (code 27). A real balance or an accounting that is unknown (nil, e.g. an extra saved
// before these fields existed) is not modelled: the sent amount is credited.
func (v *Vault) CreditedAmountIn(token string, sent *uint256.Int) (*uint256.Int, error) {
	realBalance, tokenBalance := v.RealBalances[token], v.TokenBalances[token]
	if realBalance == nil || tokenBalance == nil {
		return sent, nil
	}
	credited, underflow := new(uint256.Int).SubOverflow(new(uint256.Int).Add(realBalance, sent), tokenBalance)
	if underflow {
		return nil, ErrVaultSubOverflow
	}
	if credited.IsZero() {
		return nil, ErrVaultInvalidAmountIn
	}
	return credited, nil
}

// SyncBalancesAfterSwap mirrors the balance part of swap on the real balances: _transferIn leaves
// tokenBalances[in] = balanceOf(in) = realIn + sent and _transferOut leaves tokenBalances[out] = balanceOf(out) =
// realOut - amountOutAfterFees. A real balance that is unknown (nil) stays unknown, and so does an unknown accounting.
func (v *Vault) SyncBalancesAfterSwap(tokenIn string, sent *uint256.Int, tokenOut string, amountOutAfterFees *uint256.Int) {
	v.moveRealBalance(tokenIn, sent, big256.U0)
	v.moveRealBalance(tokenOut, big256.U0, amountOutAfterFees)
}

func (v *Vault) moveRealBalance(token string, in, out *uint256.Int) {
	realBalance := v.RealBalances[token]
	if realBalance == nil {
		return
	}
	newBalance, underflow := new(uint256.Int).SubOverflow(new(uint256.Int).Add(realBalance, in), out)
	if underflow {
		newBalance.Clear()
	}
	v.RealBalances[token] = newBalance
	if v.TokenBalances[token] != nil {
		v.TokenBalances[token] = newBalance
	}
}
