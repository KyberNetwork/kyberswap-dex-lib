package unipoolv3

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// FixtureSimulators returns, for the external tests, one simulator per state of every fixture (the state before
// and after each accepted swap), each with transient storage set and a route time, as UpdateBalance leaves them.
func FixtureSimulators(t testing.TB) []*PoolSimulator {
	t.Helper()
	var out []*PoolSimulator
	for _, name := range chainFixtures {
		fx := loadChainFixture(t, name)
		base, err := NewPoolSimulator(poolOf(t, fx))
		require.NoError(t, err)
		for _, v := range fixtureStates(t, fx) {
			st := stateOfJSON(t, v)
			st.Tx.Parked = [2]bool{false, true}
			st.Tx.SpotCache.Set = true
			st.Tx.SpotCache.D.SetUint64(12345)
			sim := base.CloneState().(*PoolSimulator)
			sim.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: &SwapInfo{post: &st, now: 1796081243}})
			out = append(out, sim)
		}
	}
	return out
}

// SameState reports whether two simulators hold the same state, transient storage and route time included.
func (s *PoolSimulator) SameState(o *PoolSimulator) bool {
	return reflect.DeepEqual(s.state, o.state) && s.routeTime == o.routeTime && s.quoteAt == o.quoteAt
}
