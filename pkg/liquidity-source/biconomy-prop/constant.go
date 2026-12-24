package biconomyprop

import (
	"errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeBiconomyProp

	methodGetPairs = "getPairs"
	methodMakers   = "makers"
	methodBoard    = "board"
	methodFeeBps   = "feeBps"

	bpsDenominator = 10_000

	defaultFeedMaxAgeMs = 3000

	// maxMakers is the venue's registry cap.
	maxMakers = 16

	// Venue swap gas: one maker fill, plus each further maker the order reaches.
	defaultGas   = 280_000
	perMemberGas = 65_000
)

var (
	ErrInvalidToken          = errors.New("biconomy-prop: tokenIn/tokenOut is not the pool pair")
	ErrInvalidReserve        = errors.New("biconomy-prop: empty reserve")
	ErrZeroAmountIn          = errors.New("biconomy-prop: zero amountIn")
	ErrInsufficientLiquidity = errors.New("biconomy-prop: amountIn exceeds live board depth")
	ErrZeroAmountOut         = errors.New("biconomy-prop: zero amountOut")
	ErrOverflow              = errors.New("biconomy-prop: uint256 overflow")
	ErrFeedStale             = errors.New("biconomy-prop: board feed response too old")
	ErrFeedInvalid           = errors.New("biconomy-prop: board feed response invalid")
	ErrTooManyMakers         = errors.New("biconomy-prop: more makers than the venue registry cap")
)
