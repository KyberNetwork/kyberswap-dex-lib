package spireprop

import "github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"

// QuoteCase is one vault.quoteAt result at Block. An empty AmountOut
// means the vault reverted or returned zero.
type QuoteCase struct {
	IndexIn   int
	Block     uint64
	AmountIn  string
	AmountOut string
}

type PoolFixture struct {
	Pool   entity.Pool
	Taker  string
	Quotes []QuoteCase
}
