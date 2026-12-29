package midas

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
)

type VaultType string

type TokenConfig struct {
	Fee       *uint256.Int `json:"fee"`
	Allowance *uint256.Int `json:"allowance"`
	Stable    bool         `json:"stable"`
}

type ChainlinkPriceRpcResult struct {
	IsBadData bool
	UpdatedAt *uint256.Int
	Price     *uint256.Int
}

type RedemptionRpcResult struct {
	Usdc                     common.Address
	RedemptionFee            *uint256.Int
	UstbBalance              *uint256.Int
	ChainlinkPrice           ChainlinkPriceRpcResult
	ChainLinkFeedPrecision   *uint256.Int
	SuperstateTokenPrecision *uint256.Int
}

type TokenConfigRpcResult struct {
	DataFeed  common.Address
	Fee       *uint256.Int
	Allowance *uint256.Int
	Stable    bool
}

type VaultStateRpcResult struct {
	MToken string

	PaymentTokens        []common.Address
	Paused               bool
	FnPaused             bool
	InstantDailyLimit    *uint256.Int
	DailyLimits          *uint256.Int
	InstantFee           *uint256.Int
	MinAmount            *uint256.Int
	TokensConfig         []TokenConfigRpcResult
	MTokenDataFeed       common.Address
	WaivedFeeRestriction bool
	MTokenDecimals       uint8

	MTokenRate *uint256.Int
	TokenRates []*uint256.Int

	// For deposit vault
	MinMTokenAmountForFirstDeposit *uint256.Int
	TotalMinted                    *uint256.Int
	MaxSupplyCap                   *uint256.Int
	MTokenTotalSupply              *uint256.Int

	// For redemption vault
	TokenBalances []*uint256.Int

	// For redemption vault with ustb
	Redemption RedemptionRpcResult

	// For redemption vault with swapper
	MToken2Balance        *uint256.Int
	SwapperVaultType      VaultType
	MTbillRedemptionVault *VaultStateRpcResult
}

type VaultState struct {
	MToken string `json:"mToken"`

	PaymentTokens        []string       `json:"paymentTokens"`
	Paused               bool           `json:"paused"`
	FnPaused             bool           `json:"fnPaused"`
	TokenConfigs         []TokenConfig  `json:"tokensConfig"`
	InstantDailyLimit    *uint256.Int   `json:"instantDailyLimit"`
	DailyLimits          *uint256.Int   `json:"dailyLimits"`
	InstantFee           *uint256.Int   `json:"instantFee"`
	MinAmount            *uint256.Int   `json:"minAmount"`
	MTokenRate           *uint256.Int   `json:"mTokenRate"`
	TokenRates           []*uint256.Int `json:"tokenRates"`
	WaivedFeeRestriction bool           `json:"waivedFeeRestriction"`
	MTokenDecimals       uint8          `json:"mTokenDecimals"`

	// For deposit vault
	MinMTokenAmountForFirstDeposit *uint256.Int `json:"minMTokenAmountForFirstDeposit,omitempty"`
	TotalMinted                    *uint256.Int `json:"totalMinted,omitempty"`
	MaxSupplyCap                   *uint256.Int `json:"maxSupplyCap,omitempty"`
	MTokenTotalSupply              *uint256.Int `json:"mTokenTotalSupply,omitempty"`

	// For redemption vault
	TokenBalances []*uint256.Int `json:"tokenBalances,omitempty"`

	// For redemption vault with ustb
	Redemption *RedemptionState `json:"redemption,omitempty"`

	// For redemption vault with swapper
	MToken1Balance        *uint256.Int `json:"mToken1Balance,omitempty"`
	MToken2Balance        *uint256.Int `json:"mToken2Balance,omitempty"`
	SwapperVaultType      VaultType    `json:"swapperVaultType,omitempty"`
	MTbillRedemptionVault *VaultState  `json:"mTbillRedemptionVault,omitempty"`
}

type RedemptionVaultWithUstbState struct {
	VaultState
	UstbRedemptionState *RedemptionState `json:"ustbRedemption,omitempty"`
}

type RedemptionState struct {
	Usdc                     common.Address  `json:"usdc"`
	RedemptionFee            *uint256.Int    `json:"redemptionFee"`
	UstbBalance              *uint256.Int    `json:"ustbBalance"`
	ChainlinkPrice           *ChainlinkPrice `json:"chainlinkPrice"`
	ChainLinkFeedPrecision   *uint256.Int    `json:"chainLinkFeedPrecision"`
	SuperstateTokenPrecision *uint256.Int    `json:"superstateTokenPrecision"`
}

type ChainlinkPrice struct {
	IsBadData bool         `json:"isBadData"`
	UpdatedAt *uint256.Int `json:"updatedAt"`
	Price     *uint256.Int `json:"price"`
}

type StaticExtra struct {
	IsDv      bool      `json:"isDv"`
	VaultType VaultType `json:"type"`
}

type Meta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type SwapInfo struct {
	IsDeposit bool `json:"isDeposit"`

	amountTokenInBase18  *uint256.Int
	amountMTokenInBase18 *uint256.Int

	gas       int64
	fee       *uint256.Int
	amountOut *uint256.Int

	mToken1AmountInBase18 *uint256.Int
	mToken2AmountInBase18 *uint256.Int
}

type IDepositVault interface {
	DepositInstant(amountTokenIn *uint256.Int, tokenIn string) (*SwapInfo, error)
	UpdateState(swapInfo *SwapInfo, tokenIn string)
	CloneState() any
	GetMToken() string
}

type IRedemptionVault interface {
	RedeemInstant(amountMTokenIn *uint256.Int, tokenOut string) (*SwapInfo, error)
	UpdateState(swapInfo *SwapInfo, tokenIn string)
	CloneState() any
	GetMTokenRate() *uint256.Int
	GetMToken() string
}

func (r *RedemptionRpcResult) ToRedemptionState() *RedemptionState {
	if r == nil {
		return nil
	}

	return &RedemptionState{
		Usdc:          r.Usdc,
		RedemptionFee: r.RedemptionFee,
		UstbBalance:   r.UstbBalance,
		ChainlinkPrice: &ChainlinkPrice{
			IsBadData: r.ChainlinkPrice.IsBadData,
			UpdatedAt: r.ChainlinkPrice.UpdatedAt,
			Price:     r.ChainlinkPrice.Price,
		},
		ChainLinkFeedPrecision:   r.ChainLinkFeedPrecision,
		SuperstateTokenPrecision: r.SuperstateTokenPrecision,
	}
}

func (v *VaultStateRpcResult) ToVaultState(mToken string, vaultType VaultType) *VaultState {
	if v == nil {
		return nil
	}

	vault := &VaultState{
		MToken: mToken,
		PaymentTokens: lo.Map(v.PaymentTokens, func(token common.Address, _ int) string {
			return hexutil.Encode(token[:])
		}),
		Paused:            v.Paused,
		FnPaused:          v.FnPaused,
		InstantDailyLimit: v.InstantDailyLimit,
		DailyLimits:       v.DailyLimits,
		InstantFee:        v.InstantFee,
		MinAmount:         v.MinAmount,
		TokenConfigs: lo.Map(v.TokensConfig, func(cfg TokenConfigRpcResult, _ int) TokenConfig {
			return TokenConfig{
				Fee:       cfg.Fee,
				Allowance: cfg.Allowance,
				Stable:    cfg.Stable,
			}
		}),
		MTokenRate: lo.Ternary(v.MTokenRate == nil, new(uint256.Int), v.MTokenRate),
		TokenRates: lo.Map(v.TokenRates, func(rate *uint256.Int, _ int) *uint256.Int {
			return lo.Ternary(rate == nil, new(uint256.Int), rate)
		}),
		WaivedFeeRestriction: v.WaivedFeeRestriction,
		MTokenDecimals:       v.MTokenDecimals,
	}

	switch vaultType {
	case depositVault:
		vault.MinMTokenAmountForFirstDeposit = v.MinMTokenAmountForFirstDeposit
		vault.TotalMinted = v.TotalMinted
		vault.MaxSupplyCap = v.MaxSupplyCap
		vault.MTokenTotalSupply = v.MTokenTotalSupply
	case redemptionVault:
		vault.TokenBalances = v.TokenBalances
	case redemptionVaultUstb:
		vault.TokenBalances = v.TokenBalances
		vault.Redemption = v.Redemption.ToRedemptionState()
	case redemptionVaultSwapper:
		vault.TokenBalances = v.TokenBalances
		vault.MToken2Balance = v.MToken2Balance
		if v.MTbillRedemptionVault != nil {
			vault.SwapperVaultType = v.SwapperVaultType
			vault.MTbillRedemptionVault = v.MTbillRedemptionVault.ToVaultState(v.MTbillRedemptionVault.MToken, v.SwapperVaultType)
		}
	}

	return vault
}
