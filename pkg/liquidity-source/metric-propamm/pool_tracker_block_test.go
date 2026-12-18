package metricpropamm

import (
	"context"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// multicall2 is the subset of the Multicall2 ABI the fake node answers.
var multicall2, _ = abi.JSON(strings.NewReader(`[
{"name":"aggregate","type":"function","stateMutability":"view",
 "inputs":[{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],
 "outputs":[{"name":"blockNumber","type":"uint256"},{"name":"returnData","type":"bytes[]"}]},
{"name":"tryAggregate","type":"function","stateMutability":"view",
 "inputs":[{"name":"requireSuccess","type":"bool"},{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],
 "outputs":[{"name":"returnData","type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]},
{"name":"tryBlockAndAggregate","type":"function","stateMutability":"view",
 "inputs":[{"name":"requireSuccess","type":"bool"},{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],
 "outputs":[{"name":"blockNumber","type":"uint256"},{"name":"blockHash","type":"bytes32"},{"name":"returnData","type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]}
]`))

type mcCall struct {
	Target   common.Address
	CallData []byte
}

type mcItem struct {
	Success    bool
	ReturnData []byte
}

// fakeNode serves the Metric HTTP API and a JSON-RPC multicall (every pool unpaused) at the chain head `head`.
type fakeNode struct {
	srv  *httptest.Server
	head int64
	fail bool // eth_call returns a JSON-RPC error

	mu      sync.Mutex
	methods []string // multicall method of every eth_call, in order
}

func newFakeNode(t *testing.T, head int64, fail bool) *fakeNode {
	n := &fakeNode{head: head, fail: fail}
	n.srv = httptest.NewServer(http.HandlerFunc(n.serve))
	t.Cleanup(n.srv.Close)
	return n
}

func (n *fakeNode) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasSuffix(r.URL.Path, "/bid_ask/batch"):
		var req struct {
			Pools []string `json:"pools"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		results := make([]string, len(req.Pools))
		for i, p := range req.Pools {
			results[i] = `{"poolAddress":"` + p + `","quote":` + batchQuote + `}`
		}
		_, _ = w.Write([]byte(`{"results":[` + strings.Join(results, ",") + `]}`))
	case strings.HasSuffix(r.URL.Path, "/bid_ask"):
		_, _ = w.Write([]byte(batchQuote))
	case r.Method == http.MethodPost && r.URL.Path == "/":
		n.serveRPC(w, r)
	default:
		w.WriteHeader(http.StatusNotFound) // /metadata: extension counts fall back to the previous value
	}
}

func (n *fakeNode) serveRPC(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Params []json.RawMessage
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	reply := func(result, errMsg string) {
		if errMsg != "" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"error":{"code":-32000,"message":"` + errMsg + `"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":"` + result + `"}`))
	}
	if n.fail {
		reply("", "node down")
		return
	}
	var call struct{ Input, Data hexutil.Bytes }
	_ = json.Unmarshal(req.Params[0], &call)
	data := call.Input
	if len(data) == 0 {
		data = call.Data
	}
	m, err := multicall2.MethodById(data[:4])
	if err != nil {
		reply("", "unknown selector")
		return
	}
	n.mu.Lock()
	n.methods = append(n.methods, m.Name)
	n.mu.Unlock()

	args, err := m.Inputs.Unpack(data[4:])
	if err != nil {
		reply("", err.Error())
		return
	}
	calls := args[len(args)-1] // the (target, callData)[] argument
	size := len(*abi.ConvertType(calls, new([]mcCall)).(*[]mcCall))
	unpaused := make([]byte, 32) // extsload(slot 0) = 0: active
	items := make([]mcItem, size)
	raw := make([][]byte, size)
	for i := range items {
		items[i] = mcItem{Success: true, ReturnData: unpaused}
		raw[i] = unpaused
	}
	head := big.NewInt(n.head)
	var out []byte
	switch m.Name {
	case "aggregate":
		out, err = m.Outputs.Pack(head, raw)
	case "tryAggregate":
		out, err = m.Outputs.Pack(items)
	default:
		out, err = m.Outputs.Pack(head, [32]byte{}, items)
	}
	if err != nil {
		reply("", err.Error())
		return
	}
	reply(hexutil.Encode(out), "")
}

func (n *fakeNode) used() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.methods...)
}

func (n *fakeNode) tracker(flag, withClient bool) *PoolTracker {
	cfg := &Config{DexID: DexType, ChainID: 8453, QuoteBlockFromRPC: flag, HTTPConfig: HTTPConfig{BaseURL: n.srv.URL}}
	if !withClient {
		return NewPoolTracker(cfg, nil)
	}
	return NewPoolTracker(cfg, ethrpc.New(n.srv.URL).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11")))
}

type blockCase struct {
	name      string
	flag      bool
	rpcFail   bool
	noClient  bool
	whitelist bool
	stored    uint64
	head      int64
	want      uint64
	method    string // multicall method the tracker must use ("" = no on-chain read)
}

func blockCases() []blockCase {
	return []blockCase{
		{name: "flag off keeps stored block", stored: 100, head: 500, want: 100, method: "tryAggregate"},
		{name: "flag on read above stored", flag: true, stored: 100, head: 500, want: 500, method: "tryBlockAndAggregate"},
		{name: "flag on read below stored", flag: true, stored: 500, head: 100, want: 500, method: "tryBlockAndAggregate"},
		{name: "flag on stored zero", flag: true, stored: 0, head: 500, want: 500, method: "tryBlockAndAggregate"},
		{name: "flag on read failed", flag: true, rpcFail: true, stored: 100, head: 500, want: 100, method: ""},
		{name: "flag on no client", flag: true, noClient: true, stored: 100, head: 500, want: 100},
		{name: "flag on whitelisted only", flag: true, whitelist: true, stored: 100, head: 500, want: 100},
	}
}

func (c blockCase) pool() entity.Pool {
	p := batchPools("0xa1")[0]
	p.BlockNumber = c.stored
	if c.whitelist {
		p.StaticExtra = `{"swapWhitelisting":true}`
	}
	return p
}

func (c blockCase) wantMethods() []string {
	if c.noClient || c.whitelist || c.method == "" {
		return nil
	}
	return []string{c.method}
}

func TestGetNewPoolStatesQuoteBlock(t *testing.T) {
	for _, c := range blockCases() {
		t.Run(c.name, func(t *testing.T) {
			n := newFakeNode(t, c.head, c.rpcFail)
			out, errs := n.tracker(c.flag, !c.noClient).GetNewPoolStates(context.Background(), []entity.Pool{c.pool()})
			require.NoError(t, errs[0])
			require.Equal(t, c.want, out[0].BlockNumber)
			require.Equal(t, c.wantMethods(), n.used())
		})
	}
}

func TestGetNewPoolStateQuoteBlock(t *testing.T) {
	for _, c := range blockCases() {
		t.Run(c.name, func(t *testing.T) {
			n := newFakeNode(t, c.head, c.rpcFail)
			out, err := n.tracker(c.flag, !c.noClient).GetNewPoolState(context.Background(), c.pool(), poolpkg.GetNewPoolStateParams{})
			require.NoError(t, err)
			require.Equal(t, c.want, out.BlockNumber)
			// The single path always uses `aggregate`, which already returns the block.
			if c.wantMethods() != nil {
				require.Equal(t, []string{"aggregate"}, n.used())
			} else {
				require.Empty(t, n.used())
			}
		})
	}
}
