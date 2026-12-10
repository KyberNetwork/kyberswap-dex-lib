package velodromev2

import (
	"context"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

// trackTokenTax returns the pool's TaxInfo for the Extra of this refresh (tokentax.Track): both
// tokens, measured against the pool itself (a Solidly-style pool flash-swaps as a V2 pair does) at
// block.
func (d *PoolTracker) trackTokenTax(ctx context.Context, p entity.Pool, block *big.Int, overrides bool,
	now int64) *tokentax.TaxInfo {
	if !d.config.TokenTax.On(false) || len(p.Tokens) != 2 {
		return nil
	}
	var stored PoolExtra
	_ = json.Unmarshal([]byte(p.Extra), &stored)
	var caller tokentax.Caller
	if c := d.ethrpcClient.GetETHClient(); c != nil {
		caller = c
	}
	return tokentax.Track(ctx, caller, tokentax.Request{Pool: p.Address, Stored: stored.TaxInfo,
		Kind: tokentax.VenueV2Pair, Venue: common.HexToAddress(p.Address),
		Tokens: []common.Address{common.HexToAddress(p.Tokens[0].Address), common.HexToAddress(p.Tokens[1].Address)},
		Block:  block, Now: now, Overrides: overrides, Config: d.config.TokenTax})
}

// CalcAmountOut prices a swap with the tokens' transfer tax (tokentax.CalcAmountOut): the pool is paid
// the input less its sell tax, and pays out the output the swapper gets before its buy tax.
func (p *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if !p.taxHandler.Taxes(params.TokenAmountIn.Token, params.TokenOut) {
		return p.calcAmountOut(params)
	}
	res, taxed, err := tokentax.CalcAmountOut(p.taxHandler, params, p.calcAmountOut)
	if err != nil {
		return nil, err
	}
	res.SwapInfo = SwapInfo{EffectiveAmountIn: taxed.EffectiveAmountIn, GrossAmountOut: taxed.GrossAmountOut}
	return res, nil
}

// CalcAmountIn is the inverse of CalcAmountOut (tokentax.CalcAmountIn).
func (p *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	if !p.taxHandler.Taxes(params.TokenIn, params.TokenAmountOut.Token) {
		return p.calcAmountIn(params)
	}
	res, taxed, err := tokentax.CalcAmountIn(p.taxHandler, params, p.calcAmountIn)
	if err != nil {
		return nil, err
	}
	res.SwapInfo = SwapInfo{EffectiveAmountIn: taxed.EffectiveAmountIn, GrossAmountOut: taxed.GrossAmountOut}
	return res, nil
}
