package unipoolv3

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// nodeServer is a JSON-RPC node over HTTP that answers from a recorded read (tracker_*.json), plus recorded block
// headers. It answers an eth_getLogs with the recorded logs of the blocks it spans, and refuses one spanning more than
// maxSpan blocks (0: no cap) with an error object, as providers do. "latest" is the recorded block; a header it holds
// no record of is null, as for a block the node does not have. It counts the calls by method and keeps the block
// spans of the eth_getLogs it answered.
type nodeServer struct {
	*httptest.Server
	t       *testing.T
	maxSpan uint64
	latest  string
	answers map[string]json.RawMessage
	filter  string
	logs    []json.RawMessage

	mu      sync.Mutex
	calls   map[string]int
	spans   [][2]uint64
	refused int
	unknown []string
}

const refusedSpanCode = -32005

func newNodeServer(t *testing.T, recorded string, maxSpan uint64, headers ...json.RawMessage) *nodeServer {
	t.Helper()
	raw, err := os.ReadFile(recorded)
	require.NoError(t, err)
	var rec recordedRPC
	require.NoError(t, json.Unmarshal(raw, &rec))
	n := &nodeServer{t: t, maxSpan: maxSpan, answers: map[string]json.RawMessage{}, calls: map[string]int{}}
	for _, c := range rec.Calls {
		require.Empty(t, c.Error)
		switch c.Method {
		case "eth_getLogs":
			var params []map[string]any
			require.NoError(t, json.Unmarshal(c.Params, &params))
			n.filter = logFilterKey(t, params[0])
			require.NoError(t, json.Unmarshal(c.Result, &n.logs))
			continue
		case "eth_getBlockByNumber":
			var params []any
			require.NoError(t, json.Unmarshal(c.Params, &params))
			n.latest = params[0].(string)
		}
		n.answers[c.Method+normalJSON(t, c.Params)] = c.Result
	}
	for _, h := range headers {
		var hdr struct {
			Number string `json:"number"`
		}
		require.NoError(t, json.Unmarshal(h, &hdr))
		n.answers["eth_getBlockByNumber"+normalJSON(t, mustMarshal(t, []any{hdr.Number, false}))] = h
	}
	n.Server = httptest.NewServer(http.HandlerFunc(n.serve))
	t.Cleanup(n.Close)
	return n
}

type nodeRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (n *nodeServer) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	batch := strings.HasPrefix(strings.TrimSpace(string(body)), "[")
	var reqs []nodeRequest
	if batch {
		err = json.Unmarshal(body, &reqs)
	} else {
		reqs = make([]nodeRequest, 1)
		err = json.Unmarshal(body, &reqs[0])
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	resps := make([]map[string]any, len(reqs))
	for i, q := range reqs {
		resps[i] = map[string]any{"jsonrpc": "2.0", "id": q.ID}
		result, rpcErr := n.answer(q)
		if rpcErr != nil {
			resps[i]["error"] = rpcErr
		} else {
			resps[i]["result"] = result
		}
	}
	w.Header().Set("Content-Type", "application/json")
	var out any = resps
	if !batch {
		out = resps[0]
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (n *nodeServer) answer(q nodeRequest) (json.RawMessage, map[string]any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls[q.Method]++
	var params []any
	if err := json.Unmarshal(q.Params, &params); err != nil {
		return nil, map[string]any{"code": -32602, "message": err.Error()}
	}
	switch q.Method {
	case "eth_getLogs":
		filter, _ := params[0].(map[string]any)
		if logFilterKey(n.t, filter) != n.filter {
			n.unknown = append(n.unknown, "eth_getLogs"+string(q.Params))
			return nil, map[string]any{"code": -32602, "message": "not the recorded filter"}
		}
		from, to := quantity(n.t, filter["fromBlock"]), quantity(n.t, filter["toBlock"])
		if n.maxSpan > 0 && to-from+1 > n.maxSpan {
			n.refused++
			return nil, map[string]any{"code": refusedSpanCode, "message": "query exceeds max block range " +
				strconv.FormatUint(n.maxSpan, 10), "data": map[string]any{"maxRange": n.maxSpan}}
		}
		n.spans = append(n.spans, [2]uint64{from, to})
		out := []json.RawMessage{}
		for _, l := range n.logs {
			var hdr struct {
				BlockNumber string `json:"blockNumber"`
			}
			require.NoError(n.t, json.Unmarshal(l, &hdr))
			if b := quantity(n.t, hdr.BlockNumber); b >= from && b <= to {
				out = append(out, l)
			}
		}
		return mustMarshal(n.t, out), nil
	case "eth_getBlockByNumber":
		if params[0] == "latest" {
			params[0] = n.latest
		}
	}
	key := q.Method + normalJSON(n.t, mustMarshal(n.t, params))
	if result, ok := n.answers[key]; ok {
		return result, nil
	}
	if q.Method == "eth_getBlockByNumber" {
		return json.RawMessage("null"), nil
	}
	n.unknown = append(n.unknown, key)
	return nil, map[string]any{"code": -32000, "message": "no recorded answer"}
}

// counts is what the node served since the last reset: the calls by method and the eth_getLogs spans answered.
func (n *nodeServer) counts() (map[string]int, [][2]uint64, int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	calls, spans, refused := n.calls, n.spans, n.refused
	n.calls, n.spans, n.refused = map[string]int{}, nil, 0
	require.Empty(n.t, n.unknown, "calls with no recorded answer")
	return calls, spans, refused
}

// tracker is a PoolTracker reading through the source's adapter over a go-ethereum client of the node.
func (n *nodeServer) tracker(t *testing.T) *PoolTracker {
	t.Helper()
	client, err := rpc.DialHTTP(n.URL)
	require.NoError(t, err)
	t.Cleanup(client.Close)
	tr, err := NewPoolTracker(testConfig(), nil)
	require.NoError(t, err)
	tr.newRPC = func() tracker.RPC { return batchRPC{client: client} }
	tr.nowUnix = func() int64 { return 1796081300 }
	return tr
}

func normalJSON(t *testing.T, raw []byte) string {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal(raw, &v))
	return string(mustMarshal(t, v))
}

func logFilterKey(t *testing.T, filter map[string]any) string {
	t.Helper()
	return normalJSON(t, mustMarshal(t, map[string]any{"address": filter["address"], "topics": filter["topics"]}))
}

func quantity(t *testing.T, v any) uint64 {
	t.Helper()
	s, ok := v.(string)
	require.True(t, ok, "quantity %v", v)
	n, err := strconv.ParseUint(strings.TrimPrefix(s, "0x"), 16, 64)
	require.NoError(t, err)
	return n
}

// requireTiling checks that the spans answered cover [from, to] exactly once, each at most maxSpan blocks wide.
func requireTiling(t *testing.T, spans [][2]uint64, from, to, maxSpan uint64) {
	t.Helper()
	require.NotEmpty(t, spans)
	sorted := slices.Clone(spans)
	slices.SortFunc(sorted, func(a, b [2]uint64) int { return cmp.Compare(a[0], b[0]) })
	next := from
	for _, s := range sorted {
		require.Equal(t, next, s[0], "spans %v", sorted)
		require.LessOrEqual(t, s[0], s[1])
		if maxSpan > 0 {
			require.LessOrEqual(t, s[1]-s[0]+1, maxSpan)
		}
		next = s[1] + 1
	}
	require.Equal(t, to+1, next, "spans %v", sorted)
}

// A node that refuses an eth_getLogs spanning more than 1 000 blocks, as many providers do: the source's adapter hands
// its error object to the state reader as the reader's own error type, so the reader splits the refused span and the
// read completes, with the state an uncapped node gives, the pair's history read once, in spans the node accepts.
func TestBatchRPC_SplitsALogSpanTheNodeRefuses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		rpc      string
		logIndex int
	}{
		{"testdata/tracker_ethereum_usdc_usdt_26531378.json", 0},
		{"testdata/tracker_arbitrum_usdt0_weth_529457618.json", 1},
	} {
		t.Run(c.rpc, func(t *testing.T) {
			t.Parallel()
			tracked := trackedPool(t, c.logIndex)
			var static StaticExtra
			require.NoError(t, json.Unmarshal([]byte(tracked.StaticExtra), &static))

			uncapped := newNodeServer(t, c.rpc, 0)
			want, err := uncapped.tracker(t).GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
			require.NoError(t, err)

			capped := newNodeServer(t, c.rpc, 1000)
			got, err := capped.tracker(t).GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			calls, spans, refused := capped.counts()
			assert.Positive(t, refused, "the node refused the wide spans")
			requireTiling(t, spans, static.CreationBlock, got.BlockNumber, 1000)
			assert.Equal(t, want, got)
			t.Logf("%d blocks of history: %d eth_getLogs (%d refused), %d calls in all", got.BlockNumber-
				static.CreationBlock+1, calls["eth_getLogs"], refused, total(calls))
		})
	}
}

// The adapter turns the error object a node answers for a call into a *tracker.RPCError, its code, message and data
// kept and the method named, as the reader's HTTP client does; an error that is no answer of the node is kept as it
// is.
func TestBatchRPC_CallErrors(t *testing.T) {
	t.Parallel()
	node := newNodeServer(t, "testdata/tracker_arbitrum_usdt0_weth_529457618.json", 1000)
	client, err := rpc.DialHTTP(node.URL)
	require.NoError(t, err)
	defer client.Close()
	var filter map[string]any
	require.NoError(t, json.Unmarshal([]byte(node.filter), &filter))
	filter["fromBlock"], filter["toBlock"] = "0x1f8a5a77", "0x1f8ee1d2"
	calls := []tracker.Call{
		{Method: "eth_getLogs", Params: []any{filter}},
		{Method: "eth_getBlockByNumber", Params: []any{"latest", false}},
	}
	require.NoError(t, batchRPC{client: client}.BatchCall(context.Background(), calls))
	var nodeErr *tracker.RPCError
	require.ErrorAs(t, calls[0].Err, &nodeErr)
	assert.Equal(t, tracker.RPCError{Code: refusedSpanCode, Message: "query exceeds max block range 1000",
		Data: json.RawMessage(`{"maxRange":1000}`)}, *nodeErr)
	assert.Equal(t, "eth_getLogs: "+nodeErr.Error(), calls[0].Err.Error())
	require.NoError(t, calls[1].Err)
	assert.Contains(t, string(calls[1].Result), `"number":"0x1f8ee1d2"`)

	assert.NoError(t, callError("eth_call", nil))
	missing := callError("eth_call", rpc.ErrMissingBatchResponse)
	assert.ErrorIs(t, missing, rpc.ErrMissingBatchResponse)
	assert.False(t, errors.As(missing, &nodeErr))
}

func total(calls map[string]int) int {
	n := 0
	for _, c := range calls {
		n += c
	}
	return n
}
