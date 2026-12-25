package dexT1

import (
	"testing"

	"github.com/holiman/uint256"

	"github.com/stretchr/testify/require"
)

// An ENABLED debt pool with no debt makes the on-chain reserve view divide by zero; deriveReserves
// must error like the chain, not panic. Disabled sides are never derived (e.g. every plasma pool has
// smart debt OFF), so zero raw amounts on a disabled side must NOT error.
func TestDeriveReserves_ZeroDebtAndDisabledSides(t *testing.T) {
	t.Parallel()
	sim := fixtureSim(t)

	cs := sim.ChainState.clone()
	cs.DebtEnabled = true
	cs.RawBorrow0 = new(uint256.Int)
	cs.RawBorrow1 = new(uint256.Int)
	_, _, err := cs.deriveReserves(18, 18)
	require.ErrorIs(t, err, ErrReservesMathPanic)

	// smart debt OFF (dexVariables2 bit 1 = 0): the chain never derives debt reserves, so zero raw
	// borrow must not panic — debt stays zero and collateral is still derived.
	cs = sim.ChainState.clone()
	cs.ColEnabled = true
	cs.DebtEnabled = false
	cs.RawBorrow0 = new(uint256.Int)
	cs.RawBorrow1 = new(uint256.Int)
	col, debt, err := cs.deriveReserves(18, 18)
	require.NoError(t, err)
	require.Zero(t, debt.Token0Debt.Sign())
	require.Zero(t, debt.Token1Debt.Sign())
	require.Zero(t, debt.Token0RealReserves.Sign())
	require.Zero(t, debt.Token1RealReserves.Sign())
	require.Positive(t, col.Token0RealReserves.Sign())

	// smart collateral OFF: collateral reserves stay zero, debt (enabled) still derived.
	cs = sim.ChainState.clone()
	cs.ColEnabled = false
	cs.DebtEnabled = true
	col, _, err = cs.deriveReserves(18, 18)
	require.NoError(t, err)
	require.Zero(t, col.Token0RealReserves.Sign())
	require.Zero(t, col.Token1RealReserves.Sign())
}
