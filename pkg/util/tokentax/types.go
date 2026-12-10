// Package tokentax measures, schedules and prices a pool's token transfer tax, the same way for
// every AMM family: a deployless probe measures the tax against the venue a swap transfers with
// (Track), the answer is kept in the pool's Extra as TaxInfo with when to measure it again (Plan,
// Update, Missed), and a simulator prices it around its own untaxed quote (CalcAmountOut,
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
	// measured again (see Plan).
	TaxCheckVersion int `json:"taxCheckVersion,omitempty"`
	// NextCheckAt is the unix time from which the tax is probed again (see Plan), CheckInterval the
	// wait, in seconds, that set it. Checked=false with a NextCheckAt: probed, no answer yet.
	NextCheckAt   int64 `json:"nextCheckAt,omitempty"`
	CheckInterval int64 `json:"checkInterval,omitempty"`
	// Block is the newest block the rates stand at: measured there, or kept on a read behind a block
	// the pool was seen at (0: unknown). It never goes back: a read behind it (a lagging node) neither
	// probes nor moves the schedule (see Track).
	Block uint64 `json:"block,omitempty"`
}

// Handler applies normalized transfer tax around the AMM calculation. Its zero value is a no-op
// handler. Simulators serialize it (msgpack, as a positional array): keep its fields as they are.
type Handler struct {
	TokenAddress string       `msgpack:"tokenAddress"`
	BuyTaxBps    *uint256.Int `msgpack:"buyTaxBps"`
	SellTaxBps   *uint256.Int `msgpack:"sellTaxBps"`
}

func isNonzeroTax(info TaxInfo) bool {
	return info.BuyTaxBps != nil && !info.BuyTaxBps.IsZero() ||
		info.SellTaxBps != nil && !info.SellTaxBps.IsZero()
}
