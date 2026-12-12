package uniswapv3

import "testing"

// BenchmarkCloneStateFixture clones the first Ethereum fixture pool.
func BenchmarkCloneStateFixture(b *testing.B) {
	sim := newFixtureSim(b)
	for b.Loop() {
		cloneSink = sim.CloneState()
	}
}

func newFixtureSim(b *testing.B) *PoolSimulator {
	sim, err := NewPoolSimulator(ethereumFixturePools(b)[0], 1)
	if err != nil {
		b.Fatal(err)
	}
	return sim
}
