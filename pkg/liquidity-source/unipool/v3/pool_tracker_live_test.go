package unipoolv3

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Live check against the deployed pairs: the tracker reads each pair's state at the node's latest block, through the
// pins, and the simulator loads it and quotes both directions (an exact output, the pair's own revert, or the
// explicit not-yet-supported refusal: never a guessed number). A second update resumes the first one's log scan; a
// read since the pair's creation at the block it read gives the same state and scan. The requests and calls of each
// update are logged. It needs ETHEREUM_RPC_URL and ARBITRUM_RPC_URL and is skipped on CI.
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
			calls := &callCounter{}
			tr.newRPC = func() tracker.RPC { return calls.wrap(batchRPC{client: live.RPC}) }
			tracked := trackedPool(t, c.logIndex)

			first, err := tr.GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			require.NotZero(t, first.BlockNumber)
			requests1 := live.Requests()
			calls1, spans1 := calls.take()
			second, err := tr.GetNewPoolState(context.Background(), first, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			requests2 := live.Requests() - requests1
			calls2, spans2 := calls.take()
			t.Logf("%s, %d blocks of history: first update at block %d, %d requests, calls %v, logs of %v; next "+
				"update at block %d, %d requests, calls %v, logs of %v", first.Address,
				first.BlockNumber-creationBlockOf(t, tracked)+1, first.BlockNumber, requests1, calls1, spans1,
				second.BlockNumber, requests2, calls2, spans2)

			scan := extraOf(t, second).LogScan
			require.NotNil(t, scan)
			require.Equal(t, second.BlockNumber, scan.Block)
			ref := tracker.PairRef{Address: tracker.MustAddress(tracked.Address), CreationBlock: creationBlockOf(t, tracked)}
			full, _, err := tracker.Read(context.Background(), batchRPC{client: live.RPC}, tr.reader, ref,
				tracker.AtNumber(second.BlockNumber))
			require.NoError(t, err)
			assert.Equal(t, canonical(t, docOf(&full.State)), canonical(t, extraOf(t, second).State))
			assert.Equal(t, full.Block.Hash.String(), scan.Hash)
			// the same ticks, plus at most those of logs a reorg in the overlap took back
			assert.Subset(t, scan.Ticks, full.Scan.Ticks)

			sim, err := NewPoolSimulator(second)
			require.NoError(t, err)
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

// callCounter counts the JSON-RPC calls a tracker sends, by method, and the block spans of its eth_getLogs.
type callCounter struct {
	mu    sync.Mutex
	calls map[string]int
	spans []string
}

func (c *callCounter) wrap(next tracker.RPC) tracker.RPC { return countedRPC{next: next, c: c} }

func (c *callCounter) take() (map[string]int, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	calls, spans := c.calls, c.spans
	c.calls, c.spans = nil, nil
	return calls, spans
}

type countedRPC struct {
	next tracker.RPC
	c    *callCounter
}

func (r countedRPC) BatchCall(ctx context.Context, calls []tracker.Call) error {
	r.c.mu.Lock()
	if r.c.calls == nil {
		r.c.calls = map[string]int{}
	}
	for _, call := range calls {
		r.c.calls[call.Method]++
		if call.Method != "eth_getLogs" || len(call.Params) == 0 {
			continue
		}
		if filter, ok := call.Params[0].(map[string]any); ok {
			r.c.spans = append(r.c.spans, fmt.Sprintf("%v-%v", filter["fromBlock"], filter["toBlock"]))
		}
	}
	r.c.mu.Unlock()
	return r.next.BatchCall(ctx, calls)
}
