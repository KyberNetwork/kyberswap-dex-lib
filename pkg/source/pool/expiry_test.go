package pool

import (
	"math"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStaleAt(t *testing.T) {
	assert.Equal(t, time.Unix(160, 0), StaleAt(100, time.Minute))
	assert.True(t, StaleAt(100, math.MaxInt64).IsZero(), "StaleCheck off never expires")
	assert.True(t, StaleAt(0, time.Minute).IsZero(), "no timestamp, no expiry")
}

func TestPoolExpiresAt(t *testing.T) {
	var p Pool
	assert.True(t, p.ExpiresAt().IsZero(), "the zero Pool never expires")

	p.SetExpiresAt(time.UnixMilli(160_900))
	assert.Equal(t, time.Unix(160, 0), p.ExpiresAt(), "truncated to the second, never later")

	cloned := p
	assert.Equal(t, p.ExpiresAt(), cloned.ExpiresAt(), "a value copy keeps the expiry")

	p.SetExpiresAt(time.Time{})
	assert.True(t, p.ExpiresAt().IsZero(), "the zero time clears it")
	p.SetExpiresAt(time.Unix(0, 0))
	assert.True(t, p.ExpiresAt().IsZero(), "the epoch clears it")
}

// The expiry stays out of JSON too, so a simulator encodes as it did before the field.
func TestPoolExpiryNotInJSON(t *testing.T) {
	p := Pool{Info: PoolInfo{Address: "0xpool", Tokens: []string{"0xa", "0xb"}}}
	before, err := json.Marshal(&p)
	require.NoError(t, err)
	p.SetExpiresAt(time.Unix(1_700_000_000, 0))
	after, err := json.Marshal(&p)
	require.NoError(t, err)
	assert.JSONEq(t, string(before), string(after))

	var decoded Pool
	require.NoError(t, json.Unmarshal(after, &decoded))
	assert.Equal(t, p.Info, decoded.Info)
	assert.True(t, decoded.ExpiresAt().IsZero())
}

type plainSim struct{ IPoolSimulator }

var _ IPoolSimulatorWithExpiry = (*Pool)(nil)

type pooledSim struct {
	IPoolSimulator
	pool Pool
}

func (s *pooledSim) ExpiresAt() time.Time { return s.pool.ExpiresAt() }

func TestIsExpired(t *testing.T) {
	sim := &pooledSim{}
	sim.pool.SetExpiresAt(StaleAt(100, time.Minute))
	assert.False(t, IsExpired(sim, time.Unix(160, 0)), "a check with > still passes at the deadline")
	assert.True(t, IsExpired(sim, time.Unix(161, 0)))

	assert.False(t, IsExpired(&pooledSim{}, time.Unix(1<<40, 0)), "a Pool without an expiry never expires")
	assert.False(t, IsExpired(plainSim{}, time.Unix(1<<40, 0)), "a simulator without ExpiresAt never expires")
}
