package tokentax

import (
	"errors"
	"fmt"
	"hash/fnv"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/time/durationjson"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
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

// CheckVersion marks TaxInfo written by this mechanism (the probe). A TaxInfo of a lower version
// is measured again (see Plan). 1: Uniswap's and PancakeSwap's FeeOnTransferDetector (uniswap-v2).
const CheckVersion = 2

// A pool's tax is probed again on a schedule kept in its TaxInfo. A taxed pool is checked every
// minimum interval, as its tax may be raised at any time; an untaxed answer equal to the last doubles
// the wait, up to the maximum, and a new or different answer starts it over. A probe that gave no
// answer keeps what is known, and is retried by its Miss, a taxed pool still every minimum interval.
const (
	MinCheckInterval int64 = 3600
	MaxCheckInterval int64 = 86400
	// SoonCheckInterval is the first wait after MissSoon.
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
	// reads its rate as the buy rate.
	QuoteSource string `json:"quoteSource" mapstructure:"quoteSource"`
}

// On reports whether tracking is on: Enabled when set, else byDefault. Setting only the intervals
// leaves a dex's default as it is.
func (c Config) On(byDefault bool) bool {
	if c.Enabled == nil {
		return byDefault
	}
	return *c.Enabled
}

// Validate rejects a QuoteSource that is set but no address.
func (c Config) Validate() error {
	if c.QuoteSource != "" && !common.IsHexAddress(c.QuoteSource) {
		return fmt.Errorf("tokenTax.quoteSource %q is not an address", c.QuoteSource)
	}
	return nil
}

func (c Config) bounds() (lo, hi int64) {
	lo, hi = int64(c.MinInterval.Duration/time.Second), int64(c.MaxInterval.Duration/time.Second)
	if lo <= 0 {
		lo = MinCheckInterval
	}
	if hi <= 0 {
		hi = max(MaxCheckInterval, lo)
	}
	return lo, max(lo, hi)
}

// Miss is why a probe gave no answer, which sets when it is tried again.
type Miss uint8

const (
	// MissTransient: the node failed, a token ran out of gas or reverted its transfer (as a launch
	// token does until trading opens), or only some tokens answered. The wait backs off from the
	// minimum, as for an unchanged answer; a stored tax waits the minimum.
	MissTransient Miss = iota
	// MissSoon: the probe could not run yet (the venue holds too little of a token, as a pool just
	// created does). The wait backs off as for MissTransient, from SoonCheckInterval.
	MissSoon
)

// Plan says whether to probe the tax now. Without a probe, keep is the TaxInfo to store. A TaxInfo
// of an older version, or written before the schedule existed (no NextCheckAt), is probed at once
// when it holds a tax or no answer; known untaxed, it is kept with a first check spread over the
// maximum interval by key (the pool's address), so a rollout does not probe every pool at once.
// stored is never modified.
func Plan(stored *TaxInfo, now int64, key string, cfg Config) (keep *TaxInfo, probe bool) {
	if stored == nil {
		return nil, true
	}
	if stored.TaxCheckVersion < CheckVersion || stored.NextCheckAt == 0 {
		if isNonzeroTax(*stored) || !stored.Checked {
			return stored, true
		}
		if stored.NextCheckAt == 0 { // a 0/0 token, stored by older trackers, is untaxed too
			_, hi := cfg.bounds()
			spread := *stored
			spread.CheckInterval = hi
			spread.NextCheckAt = now + int64(jitter(key)%uint64(hi))
			return &spread, false
		}
	}
	return stored, now >= stored.NextCheckAt
}

// Update is the TaxInfo to store after a probe at now gave answer, scheduled for the next check.
// stored is never modified.
func Update(stored, answer *TaxInfo, now int64, cfg Config) *TaxInfo {
	lo, hi := cfg.bounds()
	next := TaxInfo{Checked: true}
	if isNonzeroTax(*answer) { // a 0/0 answer for a token is the pool untaxed
		next.Token, next.BuyTaxBps, next.SellTaxBps = answer.Token, answer.BuyTaxBps, answer.SellTaxBps
	}
	interval := lo
	if !isNonzeroTax(next) && stored != nil && stored.Checked && sameAnswer(stored, &next) {
		interval = backoff(stored.CheckInterval, lo, hi)
	}
	next.TaxCheckVersion, next.CheckInterval, next.NextCheckAt = CheckVersion, interval, now+interval
	return &next
}

// Missed is the TaxInfo to store after a probe at now gave no answer, for miss: the rates stored
// (none for a pool never answered), scheduled for the next try. stored is never modified.
func Missed(stored *TaxInfo, miss Miss, now int64, cfg Config) *TaxInfo {
	lo, hi := cfg.bounds()
	var next TaxInfo
	if stored != nil {
		next = *stored
	}
	next.TaxCheckVersion = CheckVersion
	switch {
	case isNonzeroTax(next): // a tax may change at any time, and is known meanwhile: the minimum
		next.CheckInterval = lo
	case miss == MissSoon:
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

// MoreSevere reports whether a taxes more than b: a higher of its two rates, then a higher sell
// rate (a sell that reverts is 10000). A pool's TaxInfo holds one token: when both are taxed, the
// more severe is kept.
func MoreSevere(a, b *TaxInfo) bool {
	ma, mb := maxBps(a), maxBps(b)
	if c := ma.Cmp(mb); c != 0 {
		return c > 0
	}
	return bpsOf(a.SellTaxBps).Gt(bpsOf(b.SellTaxBps))
}

func maxBps(info *TaxInfo) *uint256.Int {
	buy, sell := bpsOf(info.BuyTaxBps), bpsOf(info.SellTaxBps)
	if buy.Gt(sell) {
		return buy
	}
	return sell
}

var zeroBps = new(uint256.Int)

func bpsOf(v *uint256.Int) *uint256.Int {
	if v == nil {
		return zeroBps
	}
	return v
}

// sameAnswer: the same taxed token at the same rates, or both untaxed (a 0/0 token stored by an
// older tracker included).
func sameAnswer(a, b *TaxInfo) bool {
	if !isNonzeroTax(*a) || !isNonzeroTax(*b) {
		return !isNonzeroTax(*a) && !isNonzeroTax(*b)
	}
	return a.Token == b.Token && bpsOf(a.BuyTaxBps).Eq(bpsOf(b.BuyTaxBps)) &&
		bpsOf(a.SellTaxBps).Eq(bpsOf(b.SellTaxBps))
}

func jitter(key string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return h.Sum64()
}
