package efficientprop

import (
	"encoding/json"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// staleSim is the fixture pool read through /state, its target block age ago.
func staleSim(t *testing.T, age time.Duration, staleCheck bool) *PoolSimulator {
	t.Helper()
	return staleSimOf(t, age, staleCheck, nil)
}

// staleSimOf is staleSim, its state's bound on the age that cuts it (Extra.StaleMostMs) at most.
func staleSimOf(t *testing.T, age time.Duration, staleCheck bool, most *uint64) *PoolSimulator {
	t.Helper()
	p := loadFixturePool(t)
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
	e.Builder, e.ValidUntilMs, e.StaleMostMs = true, uint64(time.Now().Add(-age).UnixMilli()), most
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

// The cut stops at the state's bound: at 0 a quote is whole to the state's end, at 2 s it loses 1.1 bps at most. A bound
// past the state's age, or none, leaves the cut as it is.
func TestStaleCutStopsAtItsBound(t *testing.T) {
	t.Parallel()
	full := staleOut(t, staleSim(t, 0, true))
	bps := func(x float64) float64 { f, _ := full.Float64(); return f * x / 1e4 }
	for _, c := range []struct {
		most uint64
		want float64
	}{{0, 0}, {2000, 1.105}, {60_000, 5.195}} {
		sim := staleSimOf(t, 13900*time.Millisecond, true, &c.most)
		got, _ := new(big.Int).Sub(full, staleOut(t, sim)).Float64()
		assert.InDelta(t, bps(c.want), got, bps(0.1), c.most)
	}
}

// The bound fades with the time between two target blocks, half of it in an hour: a calm of minutes does not undo the
// cut. A state for the same block or an earlier one keeps it, and one behind a state without a bound keeps it whole.
func TestStaleMostFadesWithTime(t *testing.T) {
	t.Parallel()
	ladders := [2][]Point{{{uint256.NewInt(1e6), uint256.NewInt(2e6)}}, {{uint256.NewInt(2e6), uint256.NewInt(1e6)}}}
	const target = uint64(1_798_750_000_000)
	most := uint64(maxAge / time.Millisecond)
	after := func(held *uint64, passed int64) uint64 {
		last, err := json.Marshal(Extra{Builder: true, Ladders: ladders, ValidUntilMs: target, StaleMostMs: held})
		require.NoError(t, err)
		got := Extra{Builder: true, Ladders: ladders, ValidUntilMs: uint64(int64(target) + passed)}.staleMost(string(last))
		require.NotNil(t, got)
		return *got
	}
	held := uint64(8000)
	assert.Equal(t, uint64(7973), after(&held, 12_000), "a block of Ethereum")
	assert.Equal(t, uint64(7999), after(&held, 450), "a block of BNB Chain")
	assert.Equal(t, held/2, after(&held, 3_600_000), "an hour")
	assert.Equal(t, held, after(&held, 0), "the same block")
	assert.Equal(t, held, after(&held, -12_000), "an earlier block")
	assert.Equal(t, most, after(nil, 12_000), "a state without a bound")
}

// A state's bound follows its listing's price: the first state is bounded by nothing below its life, each block at which
// the price stands fades it a little, a refresh in the same block not at all, and a price that moves raises it to the
// age whose cut is as much as the move.
func TestBuilderBoundsTheCutByThePricesMoves(t *testing.T) {
	r := newHeadRig(t)
	block, price := uint64(1234), uint(0)
	write := func() uint64 {
		price++
		w := quoteWordAt(block+1, 0, false, false)
		w.SetBit(w, int(100+price%20), 1)
		r.st.setEntries(slotAfter(r.n.time), block+1, map[string]stateEntry{"a": {
			cellOf(7): {quoteKey(0): common.BigToHash(w)}, create3Child(testFront, printIDs[0]): printSlots}})
		r.refresh()
		e := extraOf(t, r.p)
		require.NotEmpty(t, e.ladders()[0])
		require.NotEmpty(t, e.ladders()[1])
		require.NotNil(t, e.StaleMostMs)
		return *e.StaleMostMs
	}
	next := func() uint64 {
		block++
		r.n.mu.Lock()
		r.n.block, r.n.time = block, r.n.time+slotSeconds
		r.n.mu.Unlock()
		r.now = r.now.Add(slotSeconds * time.Second)
		return write()
	}
	move := func(num int64) {
		r.n.mu.Lock()
		defer r.n.mu.Unlock()
		for i := range r.chain.listings[1].sides[0].rungs {
			rung := &r.chain.listings[1].sides[0].rungs[i]
			rung.num, rung.den = rung.num*num, rung.den*10_000
		}
	}

	most := uint64(maxAge / time.Millisecond)
	assert.Equal(t, most, write(), "the first state")
	bound := most
	for range 30 {
		bound = bound * 300 / 301 // 12 s of the hour's fade
		require.Equal(t, bound, next(), "a price that stands")
	}
	assert.Greater(t, bound, most*9/10, "six calm minutes keep the cut")

	// as after hours of calm
	e := extraOf(t, r.p)
	e.StaleMostMs = new(uint64)
	b, err := json.Marshal(e)
	require.NoError(t, err)
	r.p.Extra = string(b)

	assert.Equal(t, uint64(1809), write(), "never under 1 bp of cut")

	move(9_998)
	moved := write()
	assert.InDelta(t, 3620, moved, 60, "2 bps, in the same block")
	assert.Equal(t, moved, write(), "the same block again")
	assert.Equal(t, moved*300/301, next(), "a block later")
	move(10_050)
	assert.Equal(t, most, next(), "50 bps are more than a state's life takes off")
}
