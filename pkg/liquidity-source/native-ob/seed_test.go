package nativeob

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	seedHead  = 100_000
	seedStart = 1_000
)

var (
	seedMulticall = common.HexToAddress("0xca11")
	seedBroker    = common.HexToAddress("0xb0")
	seedStrategy  = common.HexToAddress("0x57")
)

// fakeNode serves the API's depth and a chain where position 1 rests a bid, and pair 7 has its ask (position 3)
// filled, so that flip() rests a bid at position 2.
type fakeNode struct {
	depth     string // the API's answer, a 404 when empty
	oldestLog uint64 // getLogs before it fails
	failFirst bool   // the first getLogs fails
	apiCalls  int
	logsFrom  []uint64
}

func word(units uint64, side int) *big.Int {
	w := new(big.Int).Lsh(new(big.Int).SetUint64(units), wordOpen)
	w.SetBit(w, wordBid, uint(1-side))
	return w.Or(w.Or(w, big.NewInt(34_000_000)), new(big.Int).Lsh(seedBroker.Big(), wordOwner))
}

func (f *fakeNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/depth") {
		f.apiCalls++
		if f.depth == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(f.depth))
		return
	}
	var req struct {
		ID     json.RawMessage
		Method string
		Params []json.RawMessage
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	switch req.Method {
	case "eth_getLogs":
		var q struct{ FromBlock hexutil.Uint64 }
		_ = json.Unmarshal(req.Params[0], &q)
		f.logsFrom = append(f.logsFrom, uint64(q.FromBlock))
		if uint64(q.FromBlock) < f.oldestLog || f.failFirst && len(f.logsFrom) == 1 {
			reply["error"] = map[string]any{"code": -32000, "message": "pruned"}
		} else {
			reply["result"] = []any{}
		}
	case "eth_call":
		var msg struct{ Input, Data hexutil.Bytes }
		_ = json.Unmarshal(req.Params[0], &msg)
		reply["result"] = hexutil.Bytes(f.multicall(append(msg.Input, msg.Data...)))
	}
	_ = json.NewEncoder(w).Encode(reply)
}

// multicall answers aggregate, tryAggregate and tryBlockAndAggregate.
func (f *fakeNode) multicall(input []byte) []byte {
	arg := func(t string, components ...abi.ArgumentMarshaling) abi.Argument {
		typ, _ := abi.NewType(t, "", components)
		return abi.Argument{Type: typ}
	}
	calls := arg("tuple[]", abi.ArgumentMarshaling{Name: "target", Type: "address"},
		abi.ArgumentMarshaling{Name: "callData", Type: "bytes"})
	results := arg("tuple[]", abi.ArgumentMarshaling{Name: "success", Type: "bool"},
		abi.ArgumentMarshaling{Name: "returnData", Type: "bytes"})
	aggregate := hexutil.Encode(input[:4]) == "0x252dba42"
	in := abi.Arguments{calls}
	if !aggregate {
		in = abi.Arguments{arg("bool"), calls}
	}
	values, err := in.Unpack(input[4:])
	if err != nil {
		panic(err)
	}
	var returns [][]byte
	var tried []struct {
		Success    bool
		ReturnData []byte
	}
	flipped := false
	raw, _ := json.Marshal(values[len(values)-1])
	var list []struct {
		Target   common.Address `json:"target"`
		CallData []byte         `json:"callData"`
	}
	_ = json.Unmarshal(raw, &list)
	for _, call := range list {
		method, err := oloABI.MethodById(call.CallData)
		if err != nil {
			panic(err)
		}
		params, _ := method.Inputs.Unpack(call.CallData[4:])
		var out []any
		switch method.Name {
		case "configOf":
			out = []any{new(big.Int).Lsh(big.NewInt(1<<16|1), 208)}
		case "orderWord":
			switch pos := params[1].(uint32); {
			case pos == 1:
				out = []any{word(5, 0)}
			case pos == 2 && flipped:
				out = []any{word(3, 0)}
			case pos == 3: // filled, nothing open
				out = []any{new(big.Int).Or(new(big.Int).Lsh(big.NewInt(3), wordFilled),
					new(big.Int).Lsh(seedBroker.Big(), wordOwner))}
			default:
				out = []any{new(big.Int)}
			}
		case "strategyOf":
			out = []any{seedStrategy}
		case "legPairOf":
			out = []any{params[1].(uint32) == 3, uint32(7)}
		case "pairOf":
			out = []any{struct{ BidPos, AskPos, BidTick, AskTick uint32 }{2, 3, 1, 2}, true}
		case "flip":
			flipped = true
			out = []any{new(big.Int), new(big.Int)}
		}
		data, err := method.Outputs.Pack(out...)
		if err != nil {
			panic(err)
		}
		returns = append(returns, data)
		tried = append(tried, struct {
			Success    bool
			ReturnData []byte
		}{true, data})
	}
	var packed []byte
	switch hexutil.Encode(input[:4]) {
	case "0x252dba42":
		packed, err = abi.Arguments{arg("uint256"), arg("bytes[]")}.Pack(big.NewInt(seedHead), returns)
	case "0x399542e9":
		packed, err = abi.Arguments{arg("uint256"), arg("bytes32"), results}.Pack(big.NewInt(seedHead),
			[32]byte{}, tried)
	default:
		packed, err = abi.Arguments{results}.Pack(tried)
	}
	if err != nil {
		panic(err)
	}
	return packed
}

func testDepth(block uint64, bids, quantity string) string {
	if bids == "" {
		bids = `["1",1,"5",[{"kind":"pool","pos":1,"slot":null,"quantity":"` + quantity + `"}]]`
	}
	return fmt.Sprintf(`{"bids":[%s],"asks":[],"jitAsks":[],"jitBids":[["1",1,"3",[{"maker":"%s",`+
		`"orderListId":"%[2]s:7","quantity":"3"}]]],"view":{"block":%d}}`, bids, seedBroker.Hex(), block)
}

func refresh(t *testing.T, node *fakeNode) (entity.Pool, *PoolTracker) {
	server := httptest.NewServer(node)
	t.Cleanup(server.Close)
	tracker, err := NewPoolTracker(&Config{ChainID: 1, Core: testCore, Router: testCore, StartBlock: seedStart,
		LogRange: seedHead, FlipFactory: "0xf1", HTTP: HTTPConfig{BaseURL: server.URL}},
		ethrpc.New(server.URL).SetMulticallContract(seedMulticall))
	require.NoError(t, err)
	p, err := tracker.GetNewPoolState(t.Context(), entity.Pool{Extra: "{}",
		StaticExtra: `{"m":1,"c":"` + testCore + `"}`}, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	return p, tracker
}

func extraOf(t *testing.T, p entity.Pool) (e Extra) {
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
	return e
}

func TestSeed(t *testing.T) {
	t.Parallel()
	node := &fakeNode{depth: testDepth(seedHead-10, "", "5"), oldestLog: seedHead - 1_000}
	p, tracker := refresh(t, node)
	e := extraOf(t, p)
	require.Len(t, e.Orders[0], 1)
	// the filled leg is in neither of the API's books, only its pair is
	require.Len(t, e.Flips[0], 1)
	assert.EqualValues(t, 2, e.Flips[0][0].Pos)
	assert.Equal(t, []uint64{seedHead - 10 - reorgDepth + 1}, node.logsFrom)
	assert.EqualValues(t, seedHead-10-reorgDepth, e.Synced)

	_, err := tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.Equal(t, 1, node.apiCalls, "a seeded pool does not ask the API again")
}

func TestSeed_Fallback(t *testing.T) {
	t.Parallel()
	level := `["1",1,"5",[{"kind":"pool","pos":1,"quantity":"5"}]]`
	for name, tc := range map[string]struct {
		depth     string
		failFirst bool
	}{
		"chain not served": {},
		"not JSON":         {depth: "<html>"},
		"no view block":    {depth: testDepth(0, "", "5")},
		"truncated":        {depth: testDepth(seedHead, strings.Repeat(level+",", depthLimit-1)+level, "")},
		"missing orders":   {depth: testDepth(seedHead, "", "4")},
		"unknown kind":     {depth: testDepth(seedHead, `["1",1,"5",[{"kind":"x","quantity":"5"}]]`, "")},
		// stale beyond what the node keeps
		"logs not that old": {depth: testDepth(seedHead-10_000, "", "5"), failFirst: true},
	} {
		node := &fakeNode{depth: tc.depth, failFirst: tc.failFirst}
		p, _ := refresh(t, node)
		assert.EqualValues(t, seedStart, node.logsFrom[len(node.logsFrom)-1], name)
		assert.EqualValues(t, seedHead-reorgDepth, extraOf(t, p).Synced, name)
	}
}
