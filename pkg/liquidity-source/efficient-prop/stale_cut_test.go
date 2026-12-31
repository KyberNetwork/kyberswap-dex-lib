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
)

// staleSim is the fixture pool read through /state, its target block age ago.
func staleSim(t *testing.T, age time.Duration, staleCheck bool) *PoolSimulator {
	t.Helper()
	p := loadFixturePool(t)
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
	e.Builder, e.ValidUntilMs = true, uint64(time.Now().Add(-age).UnixMilli())
	b, err := json.Marshal(e)
	require.NoError(t, err)
	p.Extra, p.Timestamp = string(b), time.Now().Add(-age).Unix()+1
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: staleCheck}})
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

// A quote is whole for 4.5 s past its target block, loses 0.55 bps a second after that, 5.25 bps at Ethereum's oldest
// (14 s: maxAge less the allowance), and is never cut without StaleCheck.
func TestStaleCut(t *testing.T) {
	t.Parallel()
	full := staleOut(t, staleSim(t, 0, true))
	assert.Equal(t, full, staleOut(t, staleSim(t, 4300*time.Millisecond, true)), "within the leniency")
	assert.Equal(t, full, staleOut(t, staleSim(t, 14*time.Second, false)), "indexing cuts nothing")

	bps := func(x float64) float64 { f, _ := full.Float64(); return f * x / 1e4 }
	for age, want := range map[time.Duration]float64{6500 * time.Millisecond: 1.105, 13900 * time.Millisecond: 5.195} {
		got, _ := new(big.Int).Sub(full, staleOut(t, staleSim(t, age, true))).Float64()
		assert.InDelta(t, bps(want), got, bps(0.1), age) // and the test's own run time
	}
	testutil.TestCalcAmountIn(t, staleSim(t, 8*time.Second, true), 16)
}
