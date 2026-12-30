package efficientprop

import (
	"encoding/json"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// staleSim is the fixture pool read through /state, its target block age ago.
func staleSim(t *testing.T, chainID valueobject.ChainID, age time.Duration, staleCheck bool) *PoolSimulator {
	t.Helper()
	p := loadFixturePool(t)
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
	e.Builder, e.ValidUntilMs = true, uint64(time.Now().Add(-age).UnixMilli())
	b, err := json.Marshal(e)
	require.NoError(t, err)
	p.Extra, p.Timestamp = string(b), time.Now().Add(-age).Unix()+1
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, ChainID: chainID,
		Opts: pool.FactoryOpts{StaleCheck: staleCheck}})
	require.NoError(t, err)
	return sim
}

func staleOut(t *testing.T, sim *PoolSimulator) *big.Int {
	t.Helper()
	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[0], Amount: big.NewInt(1e16)}, TokenOut: sim.Info.Tokens[1]})
	require.NoError(t, err)
	return res.TokenAmountOut.Amount
}

// A quote is whole within the leniency, loses 0.75 bps a second past it, and is never cut without StaleCheck.
func TestStaleCut(t *testing.T) {
	t.Parallel()
	bsc := valueobject.ChainIDBSC
	full := staleOut(t, staleSim(t, bsc, 0, true))
	assert.Equal(t, full, staleOut(t, staleSim(t, bsc, 1500*time.Millisecond, true)), "within the leniency")
	assert.Equal(t, full, staleOut(t, staleSim(t, bsc, 6*time.Second, false)), "indexing cuts nothing")

	sim := staleSim(t, bsc, 6*time.Second, true) // 4 s past the leniency: 3 bps, and the test's own run time
	cut := new(big.Int).Sub(full, staleOut(t, sim))
	bps := func(x float64) float64 { f, _ := full.Float64(); return f * x / 1e4 }
	got, _ := cut.Float64()
	assert.InDelta(t, bps(3), got, bps(0.1))
	testutil.TestCalcAmountIn(t, sim, 16)

	// on Ethereum a state is quoted until 9 s past its block, where the cut is at its most: 1.5 bps
	sim = staleSim(t, valueobject.ChainIDEthereum, 0, true)
	end := sim.validUntilMs + 9_000
	assert.True(t, sim.validAtMs(end))
	assert.False(t, sim.validAtMs(end+1))
	sim.staleMs = end - sim.validUntilMs - uint64(staleLeniencyEthereum.Milliseconds())
	got, _ = new(big.Int).Sub(full, staleOut(t, sim)).Float64()
	assert.InDelta(t, bps(1.5), got, bps(1e-6))
}

// On a pair whose price falls 5 bps by the next block, a quote on a state of the block before is 5 bps over what the
// fill pays, less the cut. The cut starts 7 s past the state's block on Ethereum, and 2 s past it on BNB Chain.
func TestStaleCutOnAFallingPrice(t *testing.T) {
	t.Parallel()
	whole, _ := staleOut(t, staleSim(t, valueobject.ChainIDEthereum, 0, true)).Float64()
	paid := whole * (1 - 5e-4)
	for _, c := range []struct {
		chainID valueobject.ChainID
		age     time.Duration
		overBps float64
	}{
		{valueobject.ChainIDEthereum, 2 * time.Second, 5},
		{valueobject.ChainIDEthereum, 4 * time.Second, 5},
		{valueobject.ChainIDEthereum, 5 * time.Second, 5},
		{valueobject.ChainIDEthereum, 7 * time.Second, 5},
		{valueobject.ChainIDEthereum, 8 * time.Second, 4.25},
		{valueobject.ChainIDBSC, 2 * time.Second, 5},
		{valueobject.ChainIDBSC, 4 * time.Second, 3.5},
		{valueobject.ChainIDBSC, 5 * time.Second, 2.75},
		{valueobject.ChainIDBSC, 8 * time.Second, 0.5},
	} {
		quoted, _ := staleOut(t, staleSim(t, c.chainID, c.age, true)).Float64()
		assert.InDelta(t, c.overBps, (quoted-paid)/whole*1e4, 0.3, "chain %d, %s past the block", c.chainID, c.age)
	}
}
