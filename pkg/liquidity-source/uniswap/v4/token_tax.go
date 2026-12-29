package uniswapv4

import (
	"context"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// noTokenTaxHooks are the uniswap-v4 hooks whose swaps the executor does not run through its V4
// batch, which settles a taxed input before swapping: their own functions transfer the tokens another
// way (HyFi's swapExactInDirect, Angstrom's adapter), which the tax pricing does not model.
var noTokenTaxHooks = []string{valueobject.ExchangeUniswapV4HyFiProp, valueobject.ExchangeUniswapV4Angstrom}

// noTokenTax reports whether exchange is one of noTokenTaxHooks, of uniswap-v4 or of a fork
// ("<dexID>-hyfiprop", see ForkExchange).
func noTokenTax(exchange string) bool {
	for _, hook := range noTokenTaxHooks {
		if exchange == hook || strings.HasSuffix(exchange, hook[len(DexType):]) {
			return true
		}
	}
	return false
}

// taxRequest is what a refresh hands trackTokenTax once its state is accepted: the stored tax, the
// block the state was read at, the newest block the pool was read or logged at before (see
// tokentax.Request.Seen), and whether the read ran under state overrides.
type taxRequest struct {
	stored    *tokentax.TaxInfo
	block     *big.Int
	seen      uint64
	overrides bool
	now       int64
}

// trackTokenTax returns the pool's TaxInfo for the Extra of this refresh (tokentax.Track): its tokens
// that move as ERC-20s, measured against the PoolManager the pool's swaps settle with. exchange is
// the one this refresh gives the pool (ExchangeOf its hook): p.Exchange may still be the listed one.
func (t *PoolTracker) trackTokenTax(ctx context.Context, p *entity.Pool, exchange string, staticExtra StaticExtra,
	r taxRequest) *tokentax.TaxInfo {
	if !t.config.TokenTax.On(false) || noTokenTax(exchange) {
		return nil
	}
	poolManager := poolManagerOf(staticExtra, t.config.ChainID)
	if poolManager == nil {
		return r.stored
	}
	tokens := make([]common.Address, 0, len(p.Tokens))
	for i, token := range p.Tokens {
		if i < len(staticExtra.IsNative) && staticExtra.IsNative[i] {
			continue // native currency moves as value: no transfer tax
		}
		tokens = append(tokens, common.HexToAddress(token.Address))
	}
	return tokentax.Track(ctx, t.ethrpcClient.GetETHClient(), tokentax.Request{Pool: p.Address, Stored: r.stored,
		Kind: tokentax.VenueV4PoolManager, Venue: *poolManager, Tokens: tokens, Block: r.block, Now: r.now,
		Overrides: r.overrides, Seen: r.seen, Config: t.config.TokenTax})
}

// poolManagerOf is the PoolManager the pool's swaps are sent to: its own, else the official one for
// the chain, else nil. The tracker measures the tax on it and the simulator encodes it.
func poolManagerOf(staticExtra StaticExtra, chainID valueobject.ChainID) *common.Address {
	if staticExtra.PoolManager != nil {
		return staticExtra.PoolManager
	}
	if pm, ok := PoolManager[chainID]; ok {
		return &pm
	}
	return nil
}
