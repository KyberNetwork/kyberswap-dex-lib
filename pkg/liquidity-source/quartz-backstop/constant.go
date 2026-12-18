package quartzbackstop

import (
	"errors"

	pkgerrors "github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeQuartzBackstop

	// SourceKind of the vault: the share token is a cooldown vault (previewRedeem) or an Axis-style
	// async vault (convertToAssets).
	kindCooldown uint8 = 0
	kindAxis     uint8 = 1

	// vaultOf(which) reverts past the last queue; the lister asks for this many.
	maxQueues = 8

	// Gas of one instantExit (a later sale of a vault; the first sale of a vault writes fresh storage and
	// costs about 120k-140k more), measured on a mainnet fork at block 26,655,432 by TestForkExactness:
	// strUSD 549,044 and sENA 527,730 (cooldown kind), Axis sUSDx 882,459. The constants are the
	// author's round figures from KyberNetwork/ks-dex-adapter-lib#27, at or above these.
	gasCooldown = 553_057
	gasAxis     = 886_474
)

var (
	ErrInvalidConfig     = errors.New("quartz-backstop: invalid config")
	ErrInvalidPool       = errors.New("quartz-backstop: invalid pool")
	ErrInvalidState      = errors.New("quartz-backstop: invalid state")
	ErrUnsupportedSwap   = errors.New("quartz-backstop: only share token -> payout asset is supported")
	ErrZeroAmount        = errors.New("quartz-backstop: zero amount")
	ErrSourceUnavailable = errors.New("quartz-backstop: source gave no usable quote")
	ErrNoLiquidity       = errors.New("quartz-backstop: no seasoned deposits")
	ErrFaceTooSmall      = pkgerrors.WithMessage(pool.ErrSwapAmountBelowMin, "quartz-backstop: face below MIN_FACE")
	ErrFaceTooLarge      = errors.New("quartz-backstop: face above uint128")
	ErrTenor             = errors.New("quartz-backstop: cooldown is zero or above MAX_TENOR")
	ErrUtilizationCap    = errors.New("quartz-backstop: utilization cap")
	ErrDiscountTooLarge  = errors.New("quartz-backstop: discount reaches face")
	ErrSingleBuyCap      = errors.New("quartz-backstop: single-buy cap")
	ErrEpochCap          = errors.New("quartz-backstop: epoch cap")
	ErrInsufficientIdle  = errors.New("quartz-backstop: insufficient idle cash")
	ErrOverflow          = errors.New("quartz-backstop: arithmetic overflow")
)
