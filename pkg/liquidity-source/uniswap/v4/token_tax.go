package uniswapv4

import (
	"context"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	tickspkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3/ticks"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// noTokenTaxHooks are the uniswap-v4 hooks whose swaps the executor does not run through its V4
// batch, which settles the input before swapping: their own functions transfer the tokens another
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

// storedTaxInfo is the TaxInfo in the pool's current Extra, nil if none.
func storedTaxInfo(p *entity.Pool) *tokentax.TaxInfo {
	var extra struct {
		TaxInfo *tokentax.TaxInfo `json:"tT"`
	}
	_ = json.Unmarshal([]byte(p.Extra), &extra)
	return extra.TaxInfo
}

// trackTokenTax returns the pool's TaxInfo for the Extra of this refresh (tokentax.Track): its tokens
// that move as ERC-20s, measured against the PoolManager the pool's swaps settle with. exchange is
// the one this refresh gives the pool (ExchangeOf its hook): p.Exchange may still be the listed one.
func (t *PoolTracker) trackTokenTax(ctx context.Context, p *entity.Pool, exchange string, staticExtra StaticExtra,
	block *big.Int, overrides bool, now int64) *tokentax.TaxInfo {
	if !t.config.TokenTax.On(false) || noTokenTax(exchange) {
		return nil
	}
	poolManager := t.poolManagerOf(staticExtra)
	if poolManager == nil {
		return storedTaxInfo(p)
	}
	tokens := make([]common.Address, 0, len(p.Tokens))
	for i, token := range p.Tokens {
		if i < len(staticExtra.IsNative) && staticExtra.IsNative[i] {
			continue // native currency moves as value: no transfer tax
		}
		tokens = append(tokens, common.HexToAddress(token.Address))
	}
	var caller tokentax.Caller
	if c := t.ethrpcClient.GetETHClient(); c != nil {
		caller = c
	}
	return tokentax.Track(ctx, caller, tokentax.Request{Pool: p.Address, Stored: storedTaxInfo(p),
		Kind: tokentax.VenueV4PoolManager, Venue: *poolManager, Tokens: tokens, Block: block, Now: now,
		Overrides: overrides, Seen: max(p.BlockNumber, tickspkg.TicksBasedStateBlockOf(p.Extra)),
		Config: t.config.TokenTax})
}

// poolManagerOf is the PoolManager the pool's swaps are sent to (PoolSimulator.poolManager): its own,
// else the official one for the chain. The tax is measured where the swap runs.
func (t *PoolTracker) poolManagerOf(staticExtra StaticExtra) *common.Address {
	if staticExtra.PoolManager != nil {
		return staticExtra.PoolManager
	}
	if pm, ok := PoolManager[t.config.ChainID]; ok {
		return &pm
	}
	return nil
}
