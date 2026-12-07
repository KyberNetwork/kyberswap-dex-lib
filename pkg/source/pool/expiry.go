package pool

import (
	"math"
	"time"
)

// IPoolSimulatorWithExpiry is implemented by simulators whose state goes stale on the wall clock.
// ExpiresAt is the time after which building the same pool again with FactoryOpts.StaleCheck would
// reject it. The zero time means the simulator never expires.
//
// A source that runs its stale check only at build time cannot stop a caller from reusing a
// simulator built while the state was fresh. A caller that caches simulators across rebuilds
// should therefore stop reusing one once ExpiresAt has passed.
type IPoolSimulatorWithExpiry interface {
	ExpiresAt() time.Time
}

// Expiry is embedded by simulators to implement IPoolSimulatorWithExpiry. The zero value never
// expires. Embed it with the `msgpack:"-"` tag. msgpack encodes fields by position, so a new field
// would break the layout of snapshots written by older versions. A decoded simulator then never
// expires, which is safe because the expiry only matters to the caller that built it.
type Expiry struct {
	expiresAt int64 // unix seconds, 0 = never
}

// NewExpiry returns the expiry of a state stamped at timestamp (unix seconds) under a stale check
// that rejects it once it is older than maxAge. math.MaxInt64, which sources pass as maxAge when
// StaleCheck is off, and a non-positive timestamp both give the zero Expiry.
func NewExpiry(timestamp int64, maxAge time.Duration) Expiry {
	if timestamp <= 0 || maxAge == math.MaxInt64 {
		return Expiry{}
	}
	return Expiry{expiresAt: time.Unix(timestamp, 0).Add(maxAge).Unix()}
}

// NewExpiryAt returns the expiry at a given time, truncated to the second so it never falls
// later than at. The zero time gives the zero Expiry.
func NewExpiryAt(at time.Time) Expiry {
	if at.IsZero() {
		return Expiry{}
	}
	return Expiry{expiresAt: at.Unix()}
}

// NewStaleCheckExpiry is NewExpiry when staleCheck is set, and the zero Expiry otherwise, for
// simulators built without FactoryOpts.StaleCheck.
func NewStaleCheckExpiry(staleCheck bool, timestamp int64, maxAge time.Duration) Expiry {
	if !staleCheck {
		return Expiry{}
	}
	return NewExpiry(timestamp, maxAge)
}

func (e Expiry) ExpiresAt() time.Time {
	if e.expiresAt == 0 {
		return time.Time{}
	}
	return time.Unix(e.expiresAt, 0)
}

// IsExpired reports whether sim implements IPoolSimulatorWithExpiry and has expired at now.
func IsExpired(sim IPoolSimulator, now time.Time) bool {
	e, ok := sim.(IPoolSimulatorWithExpiry)
	if !ok {
		return false
	}
	at := e.ExpiresAt()
	return !at.IsZero() && now.After(at)
}
