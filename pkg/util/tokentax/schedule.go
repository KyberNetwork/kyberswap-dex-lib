package tokentax

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/time/durationjson"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	// ErrTokenTaxed: a token's transfer tax takes the whole amount on the side a swap uses.
	ErrTokenTaxed = errors.New("token transfer tax takes the whole amount")
	// ErrTaxedPartialFill: a taxed swap the pool fills only in part. The unused input would be
	// handed back, taxed again, which is not modelled.
	ErrTaxedPartialFill = errors.New("partial fill of a taxed swap")
	// ErrInvalidAmount: an amount that is not positive, or past uint256.
	ErrInvalidAmount = errors.New("invalid amount for a taxed swap")
)

// A pool's tax is probed again on a schedule kept in its TaxInfo. A taxed pool is checked every
// minimum interval, as its tax may be raised at any time; an untaxed answer after an untaxed record
// (answered or not) doubles the wait, up to the maximum, and a taxed one starts it over. A probe that gave no
// answer keeps what is known, and is retried by its missReason, a taxed pool still every minimum interval.
const (
	MinCheckInterval int64 = 3600
	MaxCheckInterval int64 = 86400
	// SoonCheckInterval is the first wait after missSoon.
	SoonCheckInterval int64 = 60
)

// Config is a dex's token tax tracking: on or off (unset: the dex's default, see On), and the
// schedule's intervals as durations ("30m", "12h"); an unset one takes the default (MinCheckInterval,
// MaxCheckInterval), and a max below the min is raised to the min.
type Config struct {
	Enabled     *bool                 `json:"enabled" mapstructure:"enabled"`
	MinInterval durationjson.Duration `json:"minInterval" mapstructure:"minInterval"`
	MaxInterval durationjson.Duration `json:"maxInterval" mapstructure:"maxInterval"`
	// QuoteSource is a V4 PoolManager on the dex's chain. For a V2 pair or Solidly-style pool the
	// probe takes the pair's other token from it to buy the token for real, so that the sell runs with
	// the pair unlocked (see TokenTaxProbe); empty, it flash-swaps and a sell hitting the pair's lock
	// is not run, so its rate is untaxed (see resolve).
	QuoteSource string `json:"quoteSource" mapstructure:"quoteSource"`
	// ProbeOrigin is the address the probe's eth_call is sent from, so its tx.origin: a wallet's, as a
	// swap has, where some tokens refuse the zero address. One unused, exempt from no token's fees nor
	// barred by any; the call sets no gas price, so it pays nothing. Empty: the zero address.
	ProbeOrigin string `json:"probeOrigin" mapstructure:"probeOrigin"`
	// ProbeGas is the gas the probe's eth_call is sent with; unset, 5M. The probe deploys its prober
	// inside the call, so a chain that charges more to deploy code needs more: MegaETH charges 10,000
	// gas per byte of it, about 41M for the prober, so 50M there. The node's eth_call cap bounds it.
	ProbeGas uint64 `json:"probeGas" mapstructure:"probeGas"`
}

// UnmarshalJSON reads a Config whose flag and gas may come as strings ("true", "50000000"), as a value
// an app sets from an environment variable does, as well as a bool and a number; an empty string is
// unset. The intervals are durations ("1h") either way.
func (c *Config) UnmarshalJSON(b []byte) error {
	type plain Config
	var raw struct {
		plain
		Enabled  json.RawMessage `json:"enabled"`
		ProbeGas json.RawMessage `json:"probeGas"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*c = Config(raw.plain)
	enabled, err := unquoted(raw.Enabled)
	if err != nil {
		return fmt.Errorf("tokenTax.enabled: %w", err)
	}
	if enabled != "" {
		on, err := strconv.ParseBool(enabled)
		if err != nil {
			return fmt.Errorf("tokenTax.enabled: %w", err)
		}
		c.Enabled = &on
	}
	gas, err := unquoted(raw.ProbeGas)
	if err != nil {
		return fmt.Errorf("tokenTax.probeGas: %w", err)
	}
	if gas != "" {
		if c.ProbeGas, err = strconv.ParseUint(gas, 10, 64); err != nil {
			return fmt.Errorf("tokenTax.probeGas: %w", err)
		}
	}
	return nil
}

// unquoted is a JSON scalar as text: a string's content, or a bool's or a number's literal; "" for
// none or null.
func unquoted(v json.RawMessage) (string, error) {
	if len(v) == 0 || string(v) == "null" {
		return "", nil
	}
	if v[0] == '"' {
		var s string
		err := json.Unmarshal(v, &s)
		return s, err
	}
	return string(v), nil
}

// gas is the gas the probe is sent with: ProbeGas, else the default.
func (c Config) gas() uint64 {
	if c.ProbeGas == 0 {
		return probeGas
	}
	return c.ProbeGas
}

// On reports whether tracking is on: Enabled when set, else byDefault. Setting only the intervals
// leaves a dex's default as it is.
func (c Config) On(byDefault bool) bool {
	if c.Enabled == nil {
		return byDefault
	}
	return *c.Enabled
}

// Validate rejects a QuoteSource or a ProbeOrigin that is set but no address.
func (c Config) Validate() error {
	if c.QuoteSource != "" && !common.IsHexAddress(c.QuoteSource) {
		return fmt.Errorf("tokenTax.quoteSource %q is not an address", c.QuoteSource)
	}
	if c.ProbeOrigin != "" && !common.IsHexAddress(c.ProbeOrigin) {
		return fmt.Errorf("tokenTax.probeOrigin %q is not an address", c.ProbeOrigin)
	}
	return nil
}

func (c Config) bounds() (lo, hi int64) {
	lo, hi = int64(c.MinInterval.Duration/time.Second), int64(c.MaxInterval.Duration/time.Second)
	if lo <= 0 {
		lo = MinCheckInterval
	}
	if hi <= 0 {
		hi = MaxCheckInterval
	}
	return lo, max(lo, hi)
}

// missReason is why a probe gave no answer, which sets when it is tried again.
type missReason uint8

const (
	// missTransient: the node failed, a token ran out of gas or reverted its transfer (as a launch
	// token does until trading opens), or only some tokens answered. The wait backs off from the
	// minimum, as for an unchanged answer; a stored tax waits the minimum.
	missTransient missReason = iota
	// missSoon: the probe could not run yet (the venue holds too little of a token, as a pool just
	// created does). The wait backs off as for missTransient, from SoonCheckInterval.
	missSoon
)

// plan says whether to probe the tax now. Without a probe, keep is the TaxInfo to store. A TaxInfo
// without a schedule (no NextCheckAt) is the old detector's, probed at once when it holds a tax, or
// a stale read's mark alone (a Block, see Track), never answered and probed at once too; a detector's
// untaxed one is kept with a first check spread over the maximum interval by key (the pool's
// address), so a rollout does not probe every pool at once. stored is never modified.
func plan(stored *TaxInfo, now int64, key string, cfg Config) (keep *TaxInfo, probe bool) {
	if stored == nil {
		return nil, true
	}
	if stored.NextCheckAt == 0 {
		if isNonzeroTax(*stored) || stored.Block > 0 { // a 0/0 token, stored by the detector, is untaxed too
			return stored, true
		}
		_, hi := cfg.bounds()
		spread := *stored
		spread.CheckInterval = hi
		spread.NextCheckAt = now + int64(jitter(key)%uint64(hi))
		return &spread, false
	}
	return stored, now >= stored.NextCheckAt
}

// update is the TaxInfo to store after a probe at now gave answer, scheduled for the next check.
// stored is never modified.
func update(stored, answer *TaxInfo, now int64, cfg Config) *TaxInfo {
	lo, hi := cfg.bounds()
	var next TaxInfo
	if isNonzeroTax(*answer) { // a 0/0 answer for a token is the pool untaxed
		next.Token, next.BuyTaxBps, next.SellTaxBps = answer.Token, answer.BuyTaxBps, answer.SellTaxBps
	}
	interval := lo
	if !isNonzeroTax(next) && stored != nil && !isNonzeroTax(*stored) {
		interval = backoff(stored.CheckInterval, lo, hi)
	}
	next.CheckInterval, next.NextCheckAt = interval, now+interval
	return &next
}

// missed is the TaxInfo to store after a probe at now gave no answer, for miss: the rates stored
// (none for a pool never answered), scheduled for the next try. stored is never modified.
func missed(stored *TaxInfo, miss missReason, now int64, cfg Config) *TaxInfo {
	lo, hi := cfg.bounds()
	var next TaxInfo
	if stored != nil {
		next = *stored
	}
	switch {
	case isNonzeroTax(next): // a tax may change at any time, and is known meanwhile: the minimum
		next.CheckInterval = lo
	case miss == missSoon:
		next.CheckInterval = backoff(next.CheckInterval, min(SoonCheckInterval, lo), hi)
	default:
		next.CheckInterval = backoff(next.CheckInterval, lo, hi)
	}
	next.NextCheckAt = now + next.CheckInterval
	return &next
}

func backoff(interval, lo, hi int64) int64 {
	if interval < lo {
		return lo
	}
	return min(2*interval, hi)
}

// moreSevere reports whether a taxes more than b: a higher of its two rates, then a higher sell
// rate (a sell that reverts is 10000), then a higher buy rate. A pool's TaxInfo holds one token:
// when both are taxed, the more severe is kept, whatever the tokens' order.
func moreSevere(a, b *TaxInfo) bool {
	ma, mb := maxBps(a), maxBps(b)
	if c := ma.Cmp(mb); c != 0 {
		return c > 0
	}
	if c := bpsOf(a.SellTaxBps).Cmp(bpsOf(b.SellTaxBps)); c != 0 {
		return c > 0
	}
	return bpsOf(a.BuyTaxBps).Gt(bpsOf(b.BuyTaxBps))
}

func maxBps(info *TaxInfo) *uint256.Int {
	return big256.Max(bpsOf(info.BuyTaxBps), bpsOf(info.SellTaxBps))
}

func bpsOf(v *uint256.Int) *uint256.Int {
	if v == nil {
		return big256.U0
	}
	return v
}

func jitter(key string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return h.Sum64()
}
