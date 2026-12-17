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

	// Gas of one sale through QuartzBackstopAdapter (KyberNetwork/ks-dex-adapter-lib#27, head
	// 66f754b), each adapter call its own transaction (forge --isolate, lastCallGas.gasTotalUsed),
	// on a mainnet fork at block 26,648,383: 100,000 shares sold into a vault seeded with 5,000,000
	// and seasoned 25 h. A later sale of a vault costs strUSD 553,057, sENA 533,495 (cooldown kind)
	// and Axis sUSDx 886,474; the constants are the larger value of each kind. The first sale of a
	// vault writes fresh storage and costs about 120k-140k more (strUSD 692,301, sENA 655,639,
	// sUSDx 1,014,821); it happens once per vault.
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
