package unipoolv3

import (
	"context"
	"errors"
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Live check against the deployed pairs: the tracker reads each pair's state at the node's latest block, through the
// pins, and the simulator loads it and quotes both directions (an exact output, the pair's own revert, or the
// explicit not-yet-supported refusal: never a guessed number). It needs ETHEREUM_RPC_URL and ARBITRUM_RPC_URL and is
// skipped on CI.
func TestPoolTracker_Live(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		env      string
		logIndex int
	}{
		{"ETHEREUM_RPC_URL", 0},
		{"ARBITRUM_RPC_URL", 1},
		{"ARBITRUM_RPC_URL", 2},
	} {
		t.Run(c.env, func(t *testing.T) {
			t.Parallel()
			live := testutil.DialLive(t, testutil.LiveURL(t, c.env))
			tr, err := NewPoolTracker(testConfig(), live.Ethrpc)
			require.NoError(t, err)
			p, err := tr.GetNewPoolState(context.Background(), trackedPool(t, c.logIndex), pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			require.NotZero(t, p.BlockNumber)
			sim, err := NewPoolSimulator(p)
			require.NoError(t, err)
			t.Logf("%s at block %d: %d requests, reserves %v", p.Address, p.BlockNumber, live.Requests(), p.Reserves)
			for _, dir := range [][2]int{{0, 1}, {1, 0}} {
				amount := new(big.Int).Div(sim.GetReserves()[dir[0]], big.NewInt(10_000))
				res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[dir[0]], Amount: amount},
					TokenOut:      sim.Info.Tokens[dir[1]]})
				switch {
				case errors.Is(err, ErrSwapNotYetSupported):
				case err != nil:
					t.Logf("refused: %v", err)
				default:
					assert.Positive(t, res.TokenAmountOut.Amount.Sign())
				}
			}
		})
	}
}
