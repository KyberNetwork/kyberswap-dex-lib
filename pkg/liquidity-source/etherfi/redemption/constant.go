package redemption

import (
	"errors"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeEtherfiRedemption

	// Token order of the pool.
	idxEETH  = 0
	idxWeETH = 1
	idxStETH = 2
	idxWETH  = 3

	// Index of an output in Extra.Outputs: native ETH (listed as WETH) and stETH.
	outETH   = 0
	outStETH = 1
)

var (
	// gas[output][input] is the redemption call alone: the average of fork measurements
	// (TestForkExactness), recipient already holding the output.
	gas = [2][2]int64{
		outETH:   {idxEETH: 234_197, idxWeETH: 277_234},
		outStETH: {idxEETH: 300_709, idxWeETH: 343_746},
	}

	// eETH burns draw on this EtherFiRateLimiter bucket, in gwei.
	eETHBurnLimitID = crypto.Keccak256Hash([]byte("EETH_BURN_LIMIT_ID"))

	uBucketUnit = uint256.NewInt(1e12) // manager bucket unit
	uGwei       = uint256.NewInt(1e9)  // eETH burn bucket unit
	uShareUnit  = uint256.NewInt(1e18)

	ErrInvalidConfig      = errors.New("etherfi-redemption: invalid config")
	ErrInvalidPool        = errors.New("etherfi-redemption: invalid pool")
	ErrUnsupportedSwap    = errors.New("etherfi-redemption: only eETH/weETH -> ETH/stETH is supported")
	ErrZeroAmount         = errors.New("etherfi-redemption: zero amount")
	ErrPaused             = errors.New("etherfi-redemption: paused")
	ErrExceededRedeemable = errors.New("etherfi-redemption: exceeded redeemable amount")
	ErrBurnRateLimit      = errors.New("etherfi-redemption: eETH burn rate limit")
	ErrStaleStETHPrice    = errors.New("etherfi-redemption: stale stETH price")
	ErrInvalidStETHPrice  = errors.New("etherfi-redemption: invalid stETH price")
	ErrNoBlockNumber      = errors.New("etherfi-redemption: no block number")
)
