// Package tokentax measures, schedules and prices a pool's token transfer tax, the same way for
// every AMM family: a deployless probe measures the tax against the venue a swap transfers with
// (Track), the answer is kept in the pool's Extra as TaxInfo with when to measure it again (plan,
// update, missed), and a simulator prices it around its own untaxed quote (CalcAmountOut,
// CalcAmountIn).
package tokentax

import (
	"github.com/holiman/uint256"
)

// TaxInfo is the normalized transfer-tax state persisted in pool Extra.
// Tax rates are expressed in basis points.
type TaxInfo struct {
	Token      string       `json:"token,omitempty"`
	BuyTaxBps  *uint256.Int `json:"buyTax,omitempty"`
	SellTaxBps *uint256.Int `json:"sellTax,omitempty"`
	Checked    bool         `json:"checked,omitempty"`
	// TaxCheckVersion marks which mechanism last wrote this TaxInfo; one below CheckVersion is
	// measured again (see plan).
	TaxCheckVersion int `json:"taxCheckVersion,omitempty"`
	// NextCheckAt is the unix time from which the tax is probed again (see plan), CheckInterval the
	// wait, in seconds, that set it. Checked=false with a NextCheckAt: probed, no answer yet.
	NextCheckAt   int64 `json:"nextCheckAt,omitempty"`
	CheckInterval int64 `json:"checkInterval,omitempty"`
	// Block is the newest block the rates stand at: measured there, or kept on a read behind a block
	// the pool was seen at (0: unknown). It never goes back: a read behind it (a lagging node) neither
	// probes nor moves the schedule (see Track).
	Block uint64 `json:"block,omitempty"`
	// SellMeasured marks a sell rate the probe measured. It is unset on a rate taken as the buy rate, or
	// on a ban for want of a measurement, when the sell could only run in the venue's lock (see
	// resolve), and on every record written before it existed: such a rate is never kept as measured.
	SellMeasured bool `json:"sellMeasured,omitempty"`
}

// Handler applies normalized transfer tax around the AMM calculation. Its zero value is a no-op
// handler. Simulators serialize it (msgpack, as a positional array): keep its fields as they are.
type Handler struct {
	TokenAddress string       `msgpack:"tokenAddress"`
	BuyTaxBps    *uint256.Int `msgpack:"buyTaxBps"`
	SellTaxBps   *uint256.Int `msgpack:"sellTaxBps"`
}

// SameRates reports a and b price the same: the same taxed token at the same rates, or both untaxed
// (a TaxInfo without rates, nil included). The schedule, the block and SellMeasured aside.
func SameRates(a, b *TaxInfo) bool {
	ta, tb := a != nil && isNonzeroTax(*a), b != nil && isNonzeroTax(*b)
	if !ta || !tb {
		return ta == tb
	}
	return a.Token == b.Token && bpsOf(a.BuyTaxBps).Eq(bpsOf(b.BuyTaxBps)) &&
		bpsOf(a.SellTaxBps).Eq(bpsOf(b.SellTaxBps))
}

func isNonzeroTax(info TaxInfo) bool {
	return info.BuyTaxBps != nil && !info.BuyTaxBps.IsZero() ||
		info.SellTaxBps != nil && !info.SellTaxBps.IsZero()
}
