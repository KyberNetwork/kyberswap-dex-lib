package nativeob

import (
	"encoding/binary"
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// testdata/pool_flips.json is mainnet market 1 (WETH/USDT) at block 26694477: 8 resting bids and 26 pending flips on
// the bid side. The expected amounts are what OloRouter.swap (no flip) and swapRoute returned for the encoded swaps.
func newFlipSim(t *testing.T) *PoolSimulator {
	data, err := os.ReadFile("testdata/pool_flips.json")
	require.NoError(t, err)
	var p entity.Pool
	require.NoError(t, json.Unmarshal(data, &p))
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	return sim
}

func TestPoolSimulator_Flips(t *testing.T) {
	t.Parallel()
	sim := newFlipSim(t)
	tokens := sim.GetTokens()
	for in, want := range map[string]struct {
		out   string
		flips int
	}{
		"10000000000000000":   {"15040875", 0},
		"500000000000000000":  {"749628181", 1},
		"1500000000000000000": {"2150215185", 6},
		"3000000000000000000": {"4232523366", 9},
	} {
		amount, _ := new(big.Int).SetString(in, 10)
		res, err := testutil.CalcAmountOutNative(sim,
			pool.TokenAmount{Token: tokens[0], Amount: amount}, tokens[1], nil)
		require.NoError(t, err, in)
		assert.Equal(t, want.out, res.TokenAmountOut.Amount.String(), in)
		info := res.SwapInfo.(SwapInfo)
		require.Len(t, info.Flips, want.flips, in)
		// each flip's entry is a pool position | tick in the list: the order the flip rests
		for _, f := range info.Flips {
			pos := binary.BigEndian.Uint32(info.List[f.Entry:])
			tick := binary.BigEndian.Uint32(info.List[f.Entry+4:])
			assert.Contains(t, sim.extra.Orders[0], Order{Pos: pos, Tick: tick, Flip: &Flip{f.Strategy, f.Pair},
				Q: orderAt(sim, pos).Q, Units: orderAt(sim, pos).Units}, in)
		}
	}
}

func orderAt(sim *PoolSimulator, pos uint32) Order {
	for _, o := range sim.extra.Orders[0] {
		if o.Maker == nil && o.Pos == pos {
			return o
		}
	}
	return Order{}
}

func TestPoolSimulator_FlipsCalcAmountIn(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: newFlipSim(t)})
}

// A flip a previous swap ran is not run again for what is left of its order.
func TestPoolSimulator_FlipsUpdateBalance(t *testing.T) {
	t.Parallel()
	sim := newFlipSim(t)
	clone := sim.CloneState()
	tokens := sim.GetTokens()
	quote := func() SwapInfo {
		res, err := testutil.CalcAmountOutNative(clone,
			pool.TokenAmount{Token: tokens[0], Amount: big.NewInt(5e17)}, tokens[1], nil)
		require.NoError(t, err)
		return res.SwapInfo.(SwapInfo)
	}
	first := quote()
	clone.UpdateState(pool.UpdateStateParams{SwapInfo: first})
	for _, f := range quote().Flips {
		assert.NotEqual(t, first.Flips[0].Pair, f.Pair)
	}
}

func TestGrown(t *testing.T) {
	t.Parallel()
	word := func(units uint64, side int, owner byte) *uint256.Int {
		w := new(uint256.Int).Lsh(uint256.NewInt(units), wordOpen)
		if side == 0 {
			w.Or(w, new(uint256.Int).Lsh(uint256.NewInt(1), wordBid))
		}
		return w.Or(w, new(uint256.Int).Lsh(uint256.NewInt(uint64(owner)), wordOwner))
	}
	for name, tc := range map[string]struct {
		before, after *uint256.Int
		want          bool
	}{
		"rested in an empty position": {new(uint256.Int), word(5, 0, 1), true},
		"added to the resting order":  {word(3, 0, 1), word(5, 0, 1), true},
		"nothing flipped":             {word(5, 0, 1), word(5, 0, 1), false},
		"the other side":              {new(uint256.Int), word(5, 1, 1), false},
		"someone else's was here":     {word(9, 0, 2), word(5, 0, 1), true},
		"failed read":                 {nil, word(5, 0, 1), false},
	} {
		_, ok := grown(1, 0, tc.before, tc.after)
		assert.Equal(t, tc.want, ok, name)
	}
}

// A filled order holds its pair's pending flip, so it stays known however long ago it filled.
func TestNextExtra_Filled(t *testing.T) {
	t.Parallel()
	key := orderKey{pos: 3}
	e := nextExtra(0, 100, 100, map[orderKey]uint64{key: 0}, [2][]Order{}, map[orderKey]common.Address{key: {1}})
	e = nextExtra(e.Synced, 10_000, 10_000, knownKeys(e), [2][]Order{}, map[orderKey]common.Address{key: {1}})
	assert.Equal(t, []IdleOrder{{Pos: 3}}, e.Idle)
}
