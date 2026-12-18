// Package tokentax measures, schedules and prices a pool's token transfer tax, the same way for
// every AMM family: a deployless probe measures the tax against the venue a swap transfers with
// (Track), the answer is kept in the pool's Extra as TaxInfo with when to measure it again (plan,
// update, missed), and a simulator prices it around its own untaxed quote (CalcAmountOut,
// CalcAmountIn).
package tokentax

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// TaxInfo is the normalized transfer-tax state persisted in pool Extra.
// Tax rates are expressed in basis points.
type TaxInfo struct {
	Token      string       `json:"token,omitempty"`
	BuyTaxBps  *uint256.Int `json:"buyTax,omitempty"`
	SellTaxBps *uint256.Int `json:"sellTax,omitempty"`
	// NextCheckAt is the unix time from which the tax is probed again (see plan), CheckInterval the
	// wait, in seconds, that set it. None: stored before the schedule existed, as the old detector's
	// records are (their checked and taxCheckVersion keys are no longer read). No rates is untaxed,
	// measured so or not yet answered alike.
	NextCheckAt   int64 `json:"nC,omitempty"`
	CheckInterval int64 `json:"cI,omitempty"`
	// Block is the newest block the rates stand at: measured there, or kept on a read behind a block
	// the pool was seen at (0: unknown). It never goes back: a read behind it (a lagging node) neither
	// probes nor moves the schedule (see Track).
	Block uint64 `json:"b,omitempty"`
	// BaseSellTaxBps is the sell rate as measured when SellTaxBps is raised for a Flap token's fee
	// sale into its PancakeSwap pair (uniswap-v2 only). The schedule is given the base rate.
	BaseSellTaxBps *uint256.Int `json:"baseSellTax,omitempty"`
	// ProbeVersion is the probe whose rules the rates follow (CurrentProbeVersion), 0 for an older record,
	// whose sell rate is not one (see current).
	ProbeVersion uint8 `json:"pv,omitempty"`
}

// Handler applies normalized transfer tax around the AMM calculation. Its zero value is a no-op
// handler. Simulators serialize it (msgpack, as a positional array): keep its fields as they are.
type Handler struct {
	TokenAddress string       `msgpack:"tokenAddress"`
	BuyTaxBps    *uint256.Int `msgpack:"buyTaxBps"`
	SellTaxBps   *uint256.Int `msgpack:"sellTaxBps"`
}

// SameRates reports a and b price the same: the same taxed token at the same rates, or both untaxed
// (a TaxInfo without rates, nil included). The schedule and the block aside.
func SameRates(a, b *TaxInfo) bool {
	ta, tb := a != nil && isNonzeroTax(*a), b != nil && isNonzeroTax(*b)
	if !ta || !tb {
		return ta == tb
	}
	return a.Token == b.Token && bpsOf(a.BuyTaxBps).Eq(bpsOf(b.BuyTaxBps)) &&
		bpsOf(a.SellTaxBps).Eq(bpsOf(b.SellTaxBps))
}

// current is info as the probe now measures it: no rate of 10000 bps or more, as a swap is priced
// (see priced), which an older record holds for a sell that reverted in the probe; and, of a record
// from an older probe (ProbeVersion below CurrentProbeVersion), no sell rate. That probe sold to a
// pair inside its flash swap and kept a sell measured on a few wei, which can read rates no trader
// pays; its buy rates are measured as now. A record it drops a rate of is the current probe's after.
// info itself when it has nothing to drop; never modified.
func (info *TaxInfo) current() *TaxInfo {
	if info == nil {
		return nil
	}
	fullBuy, fullSell := !bpsOf(info.BuyTaxBps).Lt(big256.UBasisPoint), !bpsOf(info.SellTaxBps).Lt(big256.UBasisPoint)
	oldSell := info.ProbeVersion < CurrentProbeVersion && !bpsOf(info.SellTaxBps).IsZero()
	if !fullBuy && !fullSell && !oldSell {
		return info
	}
	next := *info
	if fullBuy {
		next.BuyTaxBps = new(uint256.Int)
	}
	if fullSell || oldSell {
		next.SellTaxBps = new(uint256.Int)
	}
	if oldSell {
		next.BaseSellTaxBps, next.ProbeVersion = nil, CurrentProbeVersion
	}
	return &next
}

func isNonzeroTax(info TaxInfo) bool {
	return info.BuyTaxBps != nil && !info.BuyTaxBps.IsZero() ||
		info.SellTaxBps != nil && !info.SellTaxBps.IsZero()
}
