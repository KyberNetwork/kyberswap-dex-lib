package syntropiaprop

import (
	"errors"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeSyntropiaProp

	// Base fork swap: 92.0k buying WETH, 104.7k selling, +6k when the hourly budget is written.
	defaultGas = 111_000

	// The maker reprices about once a second and a price lives at most 60 s.
	maxAge = 15 * time.Second

	// The pool's decay fee is in millionths of the output.
	pipsOne = 1_000_000

	// The swap lands blocks later, and the pool reverts once block time passes the expiry.
	expiryMargin = 2 * time.Second
)

var (
	ErrInvalidConfig = errors.New("syntropia-prop: invalid config")
	ErrInvalidPool   = errors.New("syntropia-prop: pool is not a pair of this venue")
	ErrInvalidBook   = errors.New("syntropia-prop: lens returned an invalid book")
	ErrPriceExpired  = errors.New("syntropia-prop: pair price is expired or about to expire")
	ErrZeroAmountOut = errors.New("syntropia-prop: zero amount out")
)

var pipsOneU256 = uint256.NewInt(pipsOne)
