package firstintentprop

import (
	"errors"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeFirstIntentProp

	// A price holds at most this many levels a side.
	maxLevels = 4

	// Level offsets, widening and markups are in tenths of a basis point.
	tenthsOfBp = 100_000

	// A swap lands some blocks after its quote, at an older and so wider price, and the pair reverts
	// once the block time is past the expiry.
	landingDelay = 2 * time.Second

	// Median of the 67 calls of ks-dex-adapter-lib's FirstIntentPropAdapter in its tests on a fork of
	// Robinhood Chain, one of them a refusal: 263,241, the approval included. The largest was 266,627.
	defaultGas = 264_000
)

// arbitrumChains are the chains on Arbitrum's stack, where a contract reads the parent chain's block as
// block.number: Multicall3 answers that one, and the chain's own, by which a node names blocks and
// logs, is ArbSys's to answer.
var arbitrumChains = map[valueobject.ChainID]bool{
	valueobject.ChainIDArbitrumOne: true,
	valueobject.ChainIDRobinhood:   true,
}

// arbSys is Arbitrum's system precompile.
const arbSys = "0x0000000000000000000000000000000000000064"

var (
	ErrInvalidConfig    = errors.New("firstintent-prop: invalid config")
	ErrInvalidPool      = errors.New("firstintent-prop: invalid pool")
	ErrInvalidState     = errors.New("firstintent-prop: a read failed or was malformed")
	ErrInvalidToken     = errors.New("firstintent-prop: token is not of this pair")
	ErrZeroAmount       = errors.New("firstintent-prop: zero amount")
	ErrCallerNotAllowed = errors.New("firstintent-prop: the pair does not admit the executor")
	ErrPairNotLive      = errors.New("firstintent-prop: the pair is not live")
	ErrPriceExpired     = errors.New("firstintent-prop: price is expired or about to expire")
	ErrAboveTakeable    = errors.New("firstintent-prop: amount does not fit in the price's levels")
	ErrAbovePayoutRoom  = errors.New("firstintent-prop: output is above what the pair may pay now")
	ErrZeroAmountOut    = errors.New("firstintent-prop: zero amount out")

	uTenthsOfBp = uint256.NewInt(tenthsOfBp)
	// mid is scaled by 1e18, and a level's price by tenthsOfBp more.
	uPriceScale = new(uint256.Int).Mul(big256.TenPow(18), uTenthsOfBp)
)
