package testutil

import "testing"

// allocsTries is how many times Allocs measures f.
const allocsTries = 3

// Allocs is testing.AllocsPerRun(runs, f) at its least over three measurements. A measurement now and then counts
// allocations f does not make (the runtime's own, more often under the race detector), and a test that pins an
// exact count fails on them; f's own allocations show in every measurement.
func Allocs(runs int, f func()) float64 {
	least := testing.AllocsPerRun(runs, f)
	for range allocsTries - 1 {
		least = min(least, testing.AllocsPerRun(runs, f))
	}
	return least
}
