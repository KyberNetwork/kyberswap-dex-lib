package monolith

import (
	"errors"

	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexType = "monolith"

	lenderMethodCoin                   = "coin"
	lenderMethodPsmAsset               = "psmAsset"
	lenderMethodPsmVault               = "psmVault"
	lenderMethodPsmAssetDecimals       = "psmAssetDecimals"
	lenderMethodPsmVaultMinTotalSupply = "psmVaultMinTotalSupply"
	lenderMethodDeployTimestamp        = "deployTimestamp"
	lenderMethodImmutabilityDeadline   = "immutabilityDeadline"
	lenderMethodFreePsmAssets          = "freePsmAssets"

	vaultMethodSUsds       = "susds"
	vaultMethodTin         = "tin"
	vaultMethodTout        = "tout"
	vaultMethodChi         = "chi"
	vaultMethodRho         = "rho"
	vaultMethodSsr         = "ssr"
	vaultMethodTotalSupply = "totalSupply"
	vaultMethodBalanceOf   = "balanceOf"

	psmMethodPsm    = "psm"
	psmMethodPocket = "pocket"
	psmMethodDai    = "dai"

	coinDecimals = 18

	// Executor helper hop minus its approve, exact integer averages: invUSD and swanUSD (sUSDS
	// vault), goldUSD (Spark sUSDC vault, which also swaps through the Lite PSM).
	buyGas       int64 = 222306
	sellGas      int64 = 217589
	sparkBuyGas  int64 = 446019
	sparkSellGas int64 = 389525
)

var (
	ray = u256.TenPow(27)
	wad = u256.TenPow(18)
	bps = u256.TenPow(4)
)

var (
	ErrDeadlinePassed        = errors.New("deadline passed")
	ErrVaultSupplyTooLow     = errors.New("PSM vault total supply below minimum")
	ErrZeroAmount            = errors.New("zero amount")
	ErrInsufficientLiquidity = errors.New("insufficient PSM assets")
	ErrPsmHalted             = errors.New("PSM halted")
	ErrOverflow              = errors.New("overflow")
	ErrInvalidToken          = errors.New("invalid token")
	ErrInvalidSwapInfo       = errors.New("invalid swap info")
)
