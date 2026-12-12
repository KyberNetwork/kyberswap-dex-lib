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
//
// Every simulator that embeds Pool implements it, and never expires unless it calls SetExpiresAt.
type IPoolSimulatorWithExpiry interface {
	ExpiresAt() time.Time
}

// ExpiresAt implements IPoolSimulatorWithExpiry.
func (p *Pool) ExpiresAt() time.Time {
	if p.expiresAt == 0 {
		return time.Time{}
	}
	return time.Unix(p.expiresAt, 0)
}

// SetExpiresAt records when the state goes stale. It is truncated to the second, so it never falls
// later than at. The zero time, or a time at or before the unix epoch, clears it.
func (p *Pool) SetExpiresAt(at time.Time) {
	if at.IsZero() || at.Unix() <= 0 {
		p.expiresAt = 0
		return
	}
	p.expiresAt = at.Unix()
}

// StaleAt returns when a state stamped at timestamp (unix seconds) goes stale under a stale check
// that rejects it once it is older than maxAge. math.MaxInt64, which sources pass as maxAge when
// StaleCheck is off, and a non-positive timestamp both give the zero time.
func StaleAt(timestamp int64, maxAge time.Duration) time.Time {
	if timestamp <= 0 || maxAge == math.MaxInt64 {
		return time.Time{}
	}
	return time.Unix(timestamp, 0).Add(maxAge)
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
