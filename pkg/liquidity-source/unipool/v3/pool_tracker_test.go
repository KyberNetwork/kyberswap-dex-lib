package unipoolv3

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

// tracker_*.json hold every JSON-RPC call a read of the pair's state made at one block and the node's answer
// (eth_getProof answers keep the code hash and the values, their Merkle proofs dropped). Replayed, the tracker must
// write the state the deployed pair held at that block: the fixture of the same block, read independently.

type recordedRPC struct {
	Block uint64 `json:"block"`
	Calls []struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	} `json:"calls"`
}

// replayNode answers BatchCallContext from recorded calls. The latest block is the recorded one.
type replayNode struct {
	t       *testing.T
	block   string
	answers map[string]int
	rec     *recordedRPC
	edit    func(method string, args []any, result json.RawMessage) json.RawMessage
	calls   int
}

func newReplayNode(t *testing.T, path string) *replayNode {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var rec recordedRPC
	require.NoError(t, json.Unmarshal(raw, &rec))
	n := &replayNode{t: t, answers: map[string]int{}, rec: &rec}
	for i, c := range rec.Calls {
		n.answers[c.Method+string(c.Params)] = i
		if c.Method == "eth_getBlockByNumber" {
			var params []any
			require.NoError(t, json.Unmarshal(c.Params, &params))
			n.block = params[0].(string)
		}
	}
	return n
}

func (n *replayNode) BatchCallContext(_ context.Context, b []rpc.BatchElem) error {
	for i := range b {
		n.calls++
		args := b[i].Args
		if b[i].Method == "eth_getBlockByNumber" && len(args) == 2 && args[0] == "latest" {
			args = []any{n.block, args[1]}
		}
		p, err := json.Marshal(args)
		require.NoError(n.t, err)
		at, ok := n.answers[b[i].Method+string(p)]
		if !ok {
			return errors.New("no recorded answer for " + b[i].Method + string(p))
		}
		c := n.rec.Calls[at]
		if c.Error != "" {
			b[i].Error = errors.New(c.Error)
			continue
		}
		result := c.Result
		if n.edit != nil {
			result = n.edit(b[i].Method, args, result)
		}
		b[i].Error = json.Unmarshal(result, b[i].Result)
	}
	return nil
}

func trackedPool(t *testing.T, logIndex int) entity.Pool {
	t.Helper()
	raw, err := os.ReadFile("testdata/pair_created_logs.json")
	require.NoError(t, err)
	var logs []types.Log
	require.NoError(t, json.Unmarshal(raw, &logs))
	f, err := NewPoolFactory(poolfactory.PoolsDecoderParams[Config]{Cfg: testConfig()})
	require.NoError(t, err)
	p, err := f.DecodePoolCreated(logs[logIndex])
	require.NoError(t, err)
	return *p
}

func replayTracker(t *testing.T, node *replayNode) *PoolTracker {
	t.Helper()
	tr, err := NewPoolTracker(testConfig(), nil)
	require.NoError(t, err)
	tr.newRPC = func() tracker.RPC { return batchRPC{client: node} }
	tr.nowUnix = func() int64 { return 1796081300 }
	return tr
}

func TestPoolTracker_ReadsTheExactState(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		rpc, fixture string
		logIndex     int
	}{
		{"testdata/tracker_ethereum_usdc_usdt_26531378.json", "ethereum_usdc_usdt_26531378.json", 0},
		{"testdata/tracker_arbitrum_usdt0_weth_529457618.json", "arbitrum_usdt0_weth_529457618.json", 1},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			t.Parallel()
			node := newReplayNode(t, c.rpc)
			p, err := replayTracker(t, node).GetNewPoolState(context.Background(), trackedPool(t, c.logIndex),
				pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			assert.Equal(t, len(node.rec.Calls), node.calls, "every recorded call made once")

			var extra struct {
				State    json.RawMessage `json:"state"`
				Codehash string          `json:"codehash"`
			}
			require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
			fx := loadChainFixture(t, c.fixture)
			assert.Equal(t, canonical(t, decodeJSON(t, fx.Pre)), canonical(t, decodeJSON(t, extra.State)))
			assert.Equal(t, sdk.ImplementationCodehash, extra.Codehash)
			assert.Equal(t, node.rec.Block, p.BlockNumber)
			assert.Equal(t, int64(1796081300), p.Timestamp)

			sim, err := NewPoolSimulator(p)
			require.NoError(t, err)
			assert.Equal(t, sim.state.Token[0].BalanceOf.Dec(), p.Reserves[0])
			assert.Equal(t, sim.state.Token[1].BalanceOf.Dec(), p.Reserves[1])
		})
	}
}

// A pair whose beacon serves another implementation, or whose code is not a proxy of the beacon, loses its state:
// it is never quoted from an older read.
func TestPoolTracker_RefusesChangedPins(t *testing.T) {
	t.Parallel()
	pair := "0xd3c4fb4c2e5d7b833d1cdd13414bc9ee8b0e2341"
	for _, c := range []struct {
		name string
		edit func(method string, args []any, result json.RawMessage) json.RawMessage
	}{
		{"another implementation", func(m string, args []any, r json.RawMessage) json.RawMessage {
			if m == "eth_call" && strings.Contains(string(mustMarshal(t, args)), "0x5c60da1b") {
				return json.RawMessage(`"0x000000000000000000000000000000000000000000000000000000000000dead"`)
			}
			return r
		}},
		{"another implementation code", func(m string, args []any, r json.RawMessage) json.RawMessage {
			if m == "eth_getProof" && args[0] != pair {
				return json.RawMessage(strings.Replace(string(r), "0xd1fd7ef7", "0xd1fd7ef8", 1))
			}
			return r
		}},
		{"not a pair proxy", func(m string, args []any, r json.RawMessage) json.RawMessage {
			if m == "eth_getProof" && args[0] == pair {
				return json.RawMessage(strings.Replace(string(r), "0x9d04950d", "0x9d04950e", 1))
			}
			return r
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			node := newReplayNode(t, "testdata/tracker_arbitrum_usdt0_weth_529457618.json")
			node.edit = c.edit
			tracked := trackedPool(t, 1)
			tracked.Extra = `{"state":{},"codehash":"` + sdk.ImplementationCodehash + `"}`
			p, err := replayTracker(t, node).GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			assert.Equal(t, `{}`, p.Extra)
			assert.Equal(t, entity.PoolReserves{"0", "0"}, p.Reserves)
			_, err = NewPoolSimulator(p)
			assert.ErrorIs(t, err, ErrStateMissing)
		})
	}
}

func TestPoolTracker_SkipsOlderBlocksAndSchedules(t *testing.T) {
	t.Parallel()
	node := newReplayNode(t, "testdata/tracker_arbitrum_usdt0_weth_529457618.json")
	tracked := trackedPool(t, 1)
	tracked.BlockNumber = node.rec.Block + 1
	tr := replayTracker(t, node)
	p, err := tr.GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.Equal(t, tracked, p, "a read older than the pool's state changes nothing")
	assert.Equal(t, tracked.Timestamp+refreshSeconds, tr.NextUpdateAt(tracked))
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}
