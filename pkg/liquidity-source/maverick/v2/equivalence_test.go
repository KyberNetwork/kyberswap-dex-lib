package maverickv2

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// chainTrace quotes a seeded run of swaps, applies each to a clone of the pool it was quoted on, and records every
// quote and the final state. A quote and a clone's UpdateBalance must leave the quoted pool as it was.
func chainTrace(t *testing.T, sim *PoolSimulator, seed uint64) (string, int) {
	r := rand.New(rand.NewPCG(seed, 1))
	h := sha256.New()
	cur, applied, moved := sim, 0, 0
	for range 150 {
		in := r.IntN(2)
		tIn, tOut := cur.Info.Tokens[in], cur.Info.Tokens[1-in]
		amt := new(big.Int).Div(cur.Info.Reserves[in], big.NewInt(int64(1)<<r.IntN(30)+1))
		before := stateDump(cur.state)
		res, err := cur.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: amt}, TokenOut: tOut})
		if err != nil {
			_, _ = fmt.Fprintf(h, "out %s err %v\n", amt, err)
			continue
		}
		_, _ = fmt.Fprintf(h, "out %s %s %d\n", amt, res.TokenAmountOut.Amount, res.Gas)
		resIn, err := cur.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: *res.TokenAmountOut, TokenIn: tIn})
		if err != nil {
			_, _ = fmt.Fprintf(h, "in err %v\n", err)
		} else {
			_, _ = fmt.Fprintf(h, "in %s %d\n", resIn.TokenAmountIn.Amount, resIn.Gas)
		}
		next := cur.CloneState().(*PoolSimulator)
		next.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: amt},
			TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
		require.Equal(t, before, stateDump(cur.state), "a quote or a clone's UpdateBalance changed the quoted pool")
		applied++
		if next.state.ActiveTick != cur.state.ActiveTick {
			moved++
		}
		cur = next
	}
	_, _ = fmt.Fprintf(h, "state %s\n", stateDump(cur.state))
	t.Logf("applied %d, active tick moved %d", applied, moved)
	return fmt.Sprintf("%x", h.Sum(nil)), moved
}

// The quote path reads and writes ticks through changedTicks instead of a per-quote copy of Ticks. Quotes and
// UpdateBalance chains must match the per-quote copy exactly: these digests come from that implementation (418511fbc).
func TestTickOverlayMatchesTickMapCopy(t *testing.T) {
	want := map[string]string{
		"arb_pool_19d6.json":   "a7bfe98e5c4ca5c2f01d13501b6b3b121325f6babcb4ffe81d151f1be4d46b19",
		"ezeth_weth_707e.json": "8bbc88c897f6a688eb747d1733030a2fc15993982df8db04ad077b65ebde9d0a",
		"mavweth.json":         "cd1f1b786ca49c6af24140504d410311da44f8e877a716345b1437f1d6e4ebc2",
		"pool_data.json":       "7e9d53133e4b1f5cfe4146b8719426d6364aaf657e39dcde376024510ed3a69c",
		"moving_bin":           "f2cb119ebf4693b3ee4456e174cd636ea1cbedb2e923c9ee098517b8183cc939",
	}
	moved := 0
	for name, digest := range want {
		t.Run(name, func(t *testing.T) {
			var sim *PoolSimulator
			if name == "moving_bin" {
				sim = newMovingBinPool(t)
			} else {
				data, err := os.ReadFile("./data/" + name)
				require.NoError(t, err)
				var ep entity.Pool
				require.NoError(t, json.Unmarshal(data, &ep))
				sim, err = NewPoolSimulator(ep)
				require.NoError(t, err)
			}
			got, m := chainTrace(t, sim, 7)
			moved += m
			t.Logf("digest %s %s", name, got)
			require.Equal(t, digest, got)
		})
	}
	require.Positive(t, moved, "no swap moved the active tick: the moveBins path of UpdateBalance is not covered")
}
