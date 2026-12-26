package testutil

import (
	"testing"

	"github.com/stretchr/testify/require"
)

var allocsSink []byte

func TestAllocs(t *testing.T) {
	require.Zero(t, Allocs(10, func() {}))
	require.Equal(t, 1.0, Allocs(10, func() { allocsSink = make([]byte, 64) }))
	require.Equal(t, 2.0, Allocs(1, func() { allocsSink = make([]byte, 64); allocsSink = make([]byte, 128) }))

	// An allocation in only one of the measurements is not counted.
	calls := 0
	require.Equal(t, 1.0, Allocs(5, func() {
		calls++
		allocsSink = make([]byte, 64)
		if calls <= 6 { // the first measurement: a warm-up call, then 5
			for range 5 {
				allocsSink = make([]byte, 64)
			}
		}
	}))
	require.Equal(t, allocsTries*6, calls)
}
