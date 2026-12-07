package pool

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNewExpiry(t *testing.T) {
	assert.Equal(t, time.Unix(160, 0), NewExpiry(100, time.Minute).ExpiresAt())
	assert.True(t, NewExpiry(100, math.MaxInt64).ExpiresAt().IsZero(), "StaleCheck off never expires")
	assert.True(t, NewExpiry(0, time.Minute).ExpiresAt().IsZero(), "no timestamp, no expiry")
	assert.True(t, Expiry{}.ExpiresAt().IsZero())

	assert.Equal(t, time.Unix(160, 0), NewStaleCheckExpiry(true, 100, time.Minute).ExpiresAt())
	assert.True(t, NewStaleCheckExpiry(false, 100, time.Minute).ExpiresAt().IsZero())
}

type plainSim struct{ IPoolSimulator }

type expiringSim struct {
	IPoolSimulator
	Expiry
}

func TestIsExpired(t *testing.T) {
	sim := &expiringSim{Expiry: NewExpiry(100, time.Minute)}
	assert.False(t, IsExpired(sim, time.Unix(160, 0)), "a check with > still passes at the deadline")
	assert.True(t, IsExpired(sim, time.Unix(161, 0)))

	assert.False(t, IsExpired(&expiringSim{}, time.Unix(1<<40, 0)), "the zero Expiry never expires")
	assert.False(t, IsExpired(plainSim{}, time.Unix(1<<40, 0)), "a simulator without Expiry never expires")
}
