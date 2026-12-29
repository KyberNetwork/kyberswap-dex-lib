package upshiftvaultv2

import "errors"

const (
	DexType = "upshift-vaultv2"

	// Fork gasUsed - 21000 of deposit() to a fresh receiver, exact integer average of 10 (earnAUSD)
	// and 15 (HLPe) deposits. defaultGas is the average of the two, for vaults not measured.
	gasEarnAUSD int64 = 132956
	gasHLPe     int64 = 106578
	defaultGas  int64 = 119767

	// sentUSD (ethereum), same method, 10 deposits and 10 instantRedeem() to a fresh receiver. Redemption
	// is measured on this vault only, so it is also the default.
	gasSentUSD       int64 = 174680
	gasRedeemSentUSD int64 = 164252
	defaultRedeemGas       = gasRedeemSentUSD

	earnAUSDVault = "0x36edbf0c834591bfdfcac0ef9605528c75c406aa"
	hlpeVault     = "0x8ffdcd8a96d293f45aa044d10b899f9d71897e8a"
	sentUSDVault  = "0x74ad2f789ed583dbd141bbdafc673fe1f033718b"

	vaultMethodAsset          = "asset"
	vaultMethodLP             = "lpTokenAddress"
	vaultMethodAssetsWL       = "assetsWhitelistAddress"
	vaultMethodSendersWL      = "sendersWhitelistAddress"
	vaultMethodDepositsPaused = "depositsPaused"
	vaultMethodExternalAssets = "externalAssets"
	vaultMethodMaxDeposit     = "maxDepositAmount"
	vaultMethodTotalAssets    = "getTotalAssets"
	vaultMethodDepositCap     = "depositCap"
	wlMethodValuation         = "getTotalAssetsValuation"
	wlMethodIsWhitelisted     = "isWhitelisted"

	vaultMethodWithdrawalsPaused = "withdrawalsPaused"
	vaultMethodRedemptionFee     = "instantRedemptionFee"
	vaultMethodKeepFee           = "keepFeeInVault"
	vaultMethodMaxWithdrawal     = "maxWithdrawalAmount"
	erc20MethodBalanceOf         = "balanceOf"
	erc20MethodTotalSupply       = "totalSupply"
)

var (
	ErrInvalidSwapPath = errors.New("upshift-vaultv2: unsupported swap direction")
	ErrInvalidExtra    = errors.New("upshift-vaultv2: invalid pool extra")
	ErrZeroAmount      = errors.New("upshift-vaultv2: zero amount")
	ErrOverflow        = errors.New("upshift-vaultv2: uint256 arithmetic overflow")
	ErrDepositsPaused  = errors.New("upshift-vaultv2: deposits paused")
	ErrSenderGated     = errors.New("upshift-vaultv2: senders whitelist is set")
	ErrNoSupply        = errors.New("upshift-vaultv2: empty vault, share formula unknown")
	ErrInsufficientShr = errors.New("upshift-vaultv2: zero shares")
	ErrMaxDeposit      = errors.New("upshift-vaultv2: max deposit amount reached")
	ErrDepositCap      = errors.New("upshift-vaultv2: deposit cap reached")

	ErrWithdrawalsPaused = errors.New("upshift-vaultv2: withdrawals paused")
	ErrMaxWithdrawal     = errors.New("upshift-vaultv2: max withdrawal amount reached")
	ErrAmountTooLow      = errors.New("upshift-vaultv2: redeemed amount too low")
	ErrIdleBalance       = errors.New("upshift-vaultv2: not enough idle reference asset")
)
