package uniswapv2

import (
	"context"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// taxOnByDefault are the chains where uniswap-v2 tracks the tax unless set off: those Uniswap's and
// PancakeSwap's FeeOnTransferDetector, which tracked it before, ran on. Elsewhere it is on only when
// set (tokenTax.enabled).
var taxOnByDefault = map[valueobject.ChainID]bool{
	valueobject.ChainIDEthereum:        true,
	valueobject.ChainIDOptimism:        true,
	valueobject.ChainIDBSC:             true,
	valueobject.ChainIDPolygon:         true,
	valueobject.ChainIDBase:            true,
	valueobject.ChainIDArbitrumOne:     true,
	valueobject.ChainIDAvalancheCChain: true,
	valueobject.ChainIDUnichain:        true,
	valueobject.ChainIDLinea:           true,
	valueobject.ChainIDMegaETH:         true,
	valueobject.ChainIDMonad:           true,
	valueobject.ChainIDRobinhood:       true,
}

// trackTokenTax returns the pool's TaxInfo for the Extra of this refresh (tokentax.Track): both
// tokens, measured against the pair itself at block. A stored Flap bump is undone first: the
// schedule compares the probe with the token's own rates, and the bump is applied again after.
func (d *PoolTracker) trackTokenTax(ctx context.Context, p entity.Pool, extra Extra, block *big.Int,
	now int64) *tokentax.TaxInfo {
	if !d.config.TokenTax.On(taxOnByDefault[d.config.ChainID]) || len(p.Tokens) != 2 {
		return nil
	}
	stored := extra.TaxInfo
	if stored != nil && stored.BaseSellTaxBps != nil {
		base := *stored
		base.SellTaxBps, base.BaseSellTaxBps = stored.BaseSellTaxBps, nil
		stored = &base
	}
	return tokentax.Track(ctx, d.ethrpcClient.GetETHClient(), tokentax.Request{Pool: p.Address, Stored: stored,
		Kind: tokentax.VenueV2Pair, Venue: common.HexToAddress(p.Address),
		Tokens: []common.Address{common.HexToAddress(p.Tokens[0].Address), common.HexToAddress(p.Tokens[1].Address)},
		Block:  block, Now: now, Config: d.config.TokenTax})
}
