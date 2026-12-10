package dexT1

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// fullStateJSON snapshots every mutable part of the simulator so clone isolation can be asserted on
// the whole state, not just the reserves.
func fullStateJSON(t *testing.T, s *PoolSimulator) string {
	t.Helper()
	b, err := json.Marshal(struct {
		CS   *ChainState
		Col  CollateralReserves
		Debt DebtReserves
		Lim  DexLimits
		Res  []*big.Int
	}{s.ChainState, s.CollateralReserves, s.DebtReserves, s.DexLimits, s.Info.Reserves})
	require.NoError(t, err)
	return string(b)
}

type reuseSwap struct {
	tok string
	amt *big.Int
}

func applyReuseSeq(t *testing.T, s *PoolSimulator, swaps []reuseSwap) {
	t.Helper()
	for _, sw := range swaps {
		out := s.Info.Tokens[1]
		if sw.tok == s.Info.Tokens[1] {
			out = s.Info.Tokens[0]
		}
		in := poolpkg.TokenAmount{Token: sw.tok, Amount: sw.amt}
		r, err := s.CalcAmountOut(poolpkg.CalcAmountOutParams{TokenAmountIn: in, TokenOut: out})
		require.NoError(t, err)
		s.UpdateBalance(poolpkg.UpdateBalanceParams{TokenAmountIn: in, TokenAmountOut: *r.TokenAmountOut, SwapInfo: r.SwapInfo})
	}
}

// TestCloneIsolation_ReuseSequences runs a multi-swap reuse sequence on clones in both orders and
// asserts the original simulator's full state is untouched — CloneState must deep-copy everything
// UpdateBalance writes (ChainState words, reserves, limits, Info.Reserves) and rebuild the view.
func TestCloneIsolation_ReuseSequences(t *testing.T) {
	t.Parallel()
	orig := fixtureSim(t)
	orig.ChainState.ColEnabled, orig.ChainState.DebtEnabled = true, true
	before := fullStateJSON(t, orig)

	t0, t1 := orig.Info.Tokens[0], orig.Info.Tokens[1]
	seq := []reuseSwap{
		{t0, big.NewInt(1e18)},
		{t1, big.NewInt(5e17)},
		{t0, big.NewInt(2e18)},
	}
	rev := []reuseSwap{seq[2], seq[1], seq[0]}

	forward := orig.CloneState().(*PoolSimulator)
	applyReuseSeq(t, forward, seq)
	reverse := orig.CloneState().(*PoolSimulator)
	applyReuseSeq(t, reverse, rev)

	require.Equal(t, before, fullStateJSON(t, orig), "original state mutated by clone reuse")
	require.NotEqual(t, before, fullStateJSON(t, forward), "forward clone did not evolve")
	require.NotEqual(t, before, fullStateJSON(t, reverse), "reverse clone did not evolve")
}

// TestPoolSimulator_CalcAmountInRoundTrip exercises the exact-out inverse against CalcAmountOut via
// the shared helper on a real chain-state fixture (both smart pools enabled).
func TestPoolSimulator_CalcAmountInRoundTrip(t *testing.T) {
	t.Parallel()
	p := fixtureSim(t)
	p.ChainState.ColEnabled, p.ChainState.DebtEnabled = true, true
	testutil.TestCalcAmountIn(t, p, 16)
}
