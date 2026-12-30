package upshiftvaultv2

import "errors"

const (
	DexType = "upshift-vaultv2"

	// Fork gasUsed - 21000 of deposit() to a fresh receiver, exact integer average of 10 (earnAUSD)
	// and 15 (HLPe) deposits. defaultGas is the average of the two, for vaults not measured.
	gasEarnAUSD int64 = 132956
	gasHLPe     int64 = 106578
	defaultGas  int64 = 119767

	// Same method, 10 deposits and 10 instantRedeem() to a fresh receiver per vault. sentUSD is the
	// highest redemption, so it is the default.
	gasSentUSD         int64 = 174680
	gasRedeemSentUSD   int64 = 164252
	gasUpXRP           int64 = 135872
	gasRedeemUpXRP     int64 = 126981
	gasUpUSD           int64 = 139633
	gasRedeemUpUSD     int64 = 131549
	gasSentDUSDC       int64 = 147822
	gasRedeemSentDUSDC int64 = 141188
	gasSentCore        int64 = 147305
	gasRedeemSentCore  int64 = 137087
	defaultRedeemGas         = gasRedeemSentUSD

	earnAUSDVault  = "0x36edbf0c834591bfdfcac0ef9605528c75c406aa"
	hlpeVault      = "0x8ffdcd8a96d293f45aa044d10b899f9d71897e8a"
	sentUSDVault   = "0x74ad2f789ed583dbd141bbdafc673fe1f033718b"
	upXRPVault     = "0xbce5d7414cf39ad41385991cf2434d61252cf512"
	upUSDVault     = "0xe7ea85080426e69388ac444b72b6c4c5409d29fc"
	sentDUSDCVault = "0x27a06bbea7a8af7bcd355299e9d9e753307e9456"
	sentCoreVault  = "0xd397afacf39353d8b27e396f5fb5e223dd3ab3e9" // plasma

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
