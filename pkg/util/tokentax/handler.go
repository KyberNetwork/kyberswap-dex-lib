package tokentax

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// NewHandler builds a Handler from persisted TaxInfo. info == nil (never tracked, or an ordinary
// non-taxed pool) yields the zero-value Handler, which every method already treats as a no-op. An
// older probe's record (see TaxInfo.current) is priced without its sell rate, unless that is a Flap
// token's fee-sale rate (BaseSellTaxBps set), which the tracker reads from the token itself.
func NewHandler(info *TaxInfo) Handler {
	if info == nil {
		return Handler{}
	}
	h := Handler{
		TokenAddress: info.Token,
		BuyTaxBps:    info.BuyTaxBps,
		SellTaxBps:   info.SellTaxBps,
	}
	if info.ProbeVersion < CurrentProbeVersion && info.BaseSellTaxBps == nil {
		h.SellTaxBps = nil
	}
	return h
}

// Taxes reports a swap of tokenIn for tokenOut the tax touches, on either side.
func (h Handler) Taxes(tokenIn, tokenOut string) bool {
	return h.HasSellTax(tokenIn) || h.HasBuyTax(tokenOut)
}

func (h Handler) HasSellTax(tokenIn string) bool {
	return tokenIn == h.TokenAddress && priced(h.SellTaxBps)
}

func (h Handler) HasBuyTax(tokenOut string) bool {
	return tokenOut == h.TokenAddress && priced(h.BuyTaxBps)
}

// priced reports a rate a swap is priced with: in (0, 10000) bps. A rate of 10000 or more, which an
// older record holds for a sell that reverted in the probe, is no rate a swap can be quoted at, and
// the tax never fails a quote: that side is untaxed.
func priced(taxBps *uint256.Int) bool {
	return taxBps != nil && !taxBps.IsZero() && taxBps.Lt(big256.UBasisPoint)
}

// deductTax sets z to what a transfer of amount delivers: amount - floor(amount*taxBps/10000), in
// full precision; 0 for a tax of 10000 bps or more. z may be amount.
func deductTax(z, amount, taxBps *uint256.Int) *uint256.Int {
	if !taxBps.Lt(big256.UBasisPoint) {
		return z.Clear()
	}
	var tax uint256.Int
	big256.MulDivDown(&tax, amount, taxBps, big256.UBasisPoint)
	return z.Sub(amount, &tax)
}

// grossUpTax sets z to the least amount whose transfer delivers at least netAmount under deductTax:
// floor((net-1)*10000/(10000-taxBps)) + 1, and 0 for net 0. It reports false past uint256, or for a
// tax of 10000 bps or more (no amount delivers anything). z may be netAmount.
func grossUpTax(z, netAmount, taxBps *uint256.Int) bool {
	if netAmount.IsZero() {
		z.Clear()
		return true
	}
	if !taxBps.Lt(big256.UBasisPoint) {
		return false
	}
	var denom uint256.Int
	denom.Sub(big256.UBasisPoint, taxBps)
	z.SubUint64(netAmount, 1)
	if _, overflow := z.MulDivOverflow(z, big256.UBasisPoint, &denom); overflow || z.Eq(big256.UMax) {
		return false
	}
	z.AddUint64(z, 1)
	return true
}
