package tokentax

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// NewHandler builds a Handler from persisted TaxInfo. info == nil (never tracked, or an ordinary
// non-taxed pool) yields the zero-value Handler, which every method already treats as a no-op.
func NewHandler(info *TaxInfo) Handler {
	if info == nil {
		return Handler{}
	}
	return Handler{
		TokenAddress: info.Token,
		BuyTaxBps:    info.BuyTaxBps,
		SellTaxBps:   info.SellTaxBps,
	}
}

// Taxes reports a swap of tokenIn for tokenOut the tax touches, on either side. A simulator quotes
// any other swap straight, never through CalcAmountOut/CalcAmountIn, whose quote callback costs an
// allocation.
func (h Handler) Taxes(tokenIn, tokenOut string) bool {
	return h.HasSellTax(tokenIn) || h.HasBuyTax(tokenOut)
}

func (h Handler) HasSellTax(tokenIn string) bool {
	return tokenIn == h.TokenAddress && h.SellTaxBps != nil && !h.SellTaxBps.IsZero()
}

func (h Handler) ApplySellTax(tokenIn string, amountIn *uint256.Int) *uint256.Int {
	if !h.HasSellTax(tokenIn) {
		return amountIn
	}
	return deductTax(amountIn, h.SellTaxBps)
}

func (h Handler) HasBuyTax(tokenOut string) bool {
	return tokenOut == h.TokenAddress && h.BuyTaxBps != nil && !h.BuyTaxBps.IsZero()
}

func (h Handler) ApplyBuyTax(tokenOut string, grossOut *uint256.Int) *uint256.Int {
	if !h.HasBuyTax(tokenOut) {
		return grossOut
	}
	return deductTax(grossOut, h.BuyTaxBps)
}

func (h Handler) GrossUpSellTax(tokenIn string, netIn *uint256.Int) *uint256.Int {
	if !h.HasSellTax(tokenIn) {
		return netIn
	}
	return grossUpTax(netIn, h.SellTaxBps)
}

func (h Handler) GrossUpBuyTax(tokenOut string, netOut *uint256.Int) *uint256.Int {
	if !h.HasBuyTax(tokenOut) {
		return netOut
	}
	return grossUpTax(netOut, h.BuyTaxBps)
}

// Blocked reports a tax that takes the whole amount on the side a swap uses: selling tokenIn or
// buying tokenOut is then impossible.
func (h Handler) Blocked(tokenIn, tokenOut string) bool {
	return h.HasSellTax(tokenIn) && !h.SellTaxBps.Lt(big256.UBasisPoint) ||
		h.HasBuyTax(tokenOut) && !h.BuyTaxBps.Lt(big256.UBasisPoint)
}

// deductTax is what a transfer of amount delivers: amount - floor(amount*taxBps/10000), in full
// precision; 0 for a tax of 10000 bps or more.
func deductTax(amount, taxBps *uint256.Int) *uint256.Int {
	var tax uint256.Int
	if !taxBps.Lt(big256.UBasisPoint) {
		return &tax
	}
	big256.MulDivDown(&tax, amount, taxBps, big256.UBasisPoint)
	return tax.Sub(amount, &tax)
}

// grossUpTax is the least amount whose transfer delivers at least netAmount under deductTax:
// floor((net-1)*10000/(10000-taxBps)) + 1, and 0 for net 0. Past uint256, or for a tax of 10000 bps
// or more (no amount delivers anything), it is MaxUint256, which no pool can move.
func grossUpTax(netAmount, taxBps *uint256.Int) *uint256.Int {
	var gross, denom uint256.Int
	if netAmount.IsZero() {
		return &gross
	}
	if !taxBps.Lt(big256.UBasisPoint) {
		return gross.SetAllOne()
	}
	denom.Sub(big256.UBasisPoint, taxBps)
	gross.SubUint64(netAmount, 1)
	if _, overflow := gross.MulDivOverflow(&gross, big256.UBasisPoint, &denom); overflow || gross.Eq(big256.UMax) {
		return gross.SetAllOne()
	}
	return gross.AddUint64(&gross, 1)
}
