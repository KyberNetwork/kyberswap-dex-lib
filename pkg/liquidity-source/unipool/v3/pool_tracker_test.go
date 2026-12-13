package unipoolv3

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// node is a JSON-RPC node holding one pair's state at one block.
type node struct {
	Head     struct{ Number, Timestamp hexutil.Uint64 }
	Balances map[common.Address]hexutil.U256
	Storage  map[common.Hash]hexutil.U256
	Logs     []map[string]any
	Proxy    hexutil.Bytes // the pair's own code

	code    hexutil.Bytes // of the implementation
	hash    common.Hash   // of the latest block
	maxSpan hexutil.Uint64
	logErr  string              // the error every query of logs gets, when set
	asked   int                 // the queries of logs asked
	logsOf  [][2]hexutil.Uint64 // the spans of blocks whose logs were answered
	proxied int                 // the reads of the pair's own code
}

func newNode(t *testing.T) *node {
	raw, err := os.ReadFile("testdata/node.json")
	require.NoError(t, err)
	n := &node{code: hexutil.Bytes{1}, hash: common.Hash{1}}
	require.NoError(t, json.Unmarshal(raw, n))
	return n
}

func (n *node) GetBlockByNumber(string, bool) map[string]any {
	return map[string]any{"number": n.Head.Number, "timestamp": n.Head.Timestamp, "hash": n.hash}
}

// implementation is the address implementation() returns.
var implementation = common.BytesToAddress([]byte{0xaa})

func (n *node) GetCode(address common.Address, _ any) hexutil.Bytes {
	if address == implementation {
		return n.code
	}
	n.proxied++
	return n.Proxy
}

func (n *node) GetLogs(q struct{ FromBlock, ToBlock hexutil.Uint64 }) ([]map[string]any, error) {
	if n.asked++; n.logErr != "" {
		return nil, errors.New(n.logErr)
	}
	if n.maxSpan > 0 && q.ToBlock-q.FromBlock >= n.maxSpan {
		return nil, errors.New("range too wide")
	}
	n.logsOf = append(n.logsOf, [2]hexutil.Uint64{q.FromBlock, q.ToBlock})
	logs := []map[string]any{}
	for _, l := range n.Logs {
		if b := hexutil.MustDecodeUint64(l["blockNumber"].(string)); b >= uint64(q.FromBlock) && b <= uint64(q.ToBlock) {
			l["blockHash"] = n.hash
			logs = append(logs, l)
		}
	}
	return logs, nil
}

func (n *node) Call(msg struct {
	To   common.Address
	Data hexutil.Bytes
}, _ map[string]any, overrides *map[common.Address]any) (out hexutil.Bytes, _ error) {
	switch {
	case overrides != nil: // the storage reader at the pair's address
		for slot := range chunks(msg.Data) {
			out = append(out, word(n.Storage[slot])...)
		}
	case len(msg.Data) == 4: // implementation()
		out = common.LeftPadBytes(implementation[:], 32)
	default: // balanceOf(pair)
		out = word(n.Balances[msg.To])
	}
	return out, nil
}

func word(v hexutil.U256) []byte { return common.BytesToHash((*uint256.Int)(&v).Bytes()).Bytes() }

func chunks(data []byte) func(func(common.Hash) bool) {
	return func(yield func(common.Hash) bool) {
		for ; len(data) > 0 && yield(common.BytesToHash(data[:32])); data = data[32:] {
		}
	}
}

// tracker is a tracker reading the node, for the implementation code it serves now and the deployed pairs' own code.
func (n *node) tracker(t *testing.T) *PoolTracker {
	server := rpc.NewServer()
	require.NoError(t, server.RegisterName("eth", n))
	client := rpc.DialInProc(server)
	t.Cleanup(client.Close)
	return &PoolTracker{config: testConfig(), reader: tracker.NewReader(client,
		common.HexToAddress(testConfig().BeaconAddress), crypto.Keccak256Hash(n.code),
		common.HexToHash(sdk.ProxyCodehash))}
}

func TestPoolTracker(t *testing.T) {
	t.Parallel()
	var want *chainCase
	for _, c := range chainCases(t) {
		if c.Name == "USDC/USDT, lent collateral" {
			want = c
		}
	}
	require.NotNil(t, want)
	created := want.Pool
	created.Extra, created.StaticExtra, created.BlockNumber = "{}", `{"creationBlock":26527061}`, 26527061

	// the pair's state from its creation, then again from there, whatever span of logs the node answers at once
	for _, maxSpan := range []hexutil.Uint64{0, 1000} {
		n := newNode(t)
		n.maxSpan = maxSpan
		tr := n.tracker(t)
		first, err := tr.GetNewPoolState(t.Context(), created, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		assertState(t, want.Pool, first)
		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(first.Extra), &extra))
		assert.Equal(t, &[2][2]int64{{4_725, -3_775}, {8_709, -2_091}}, extra.TokenGasSkew) // USDC, USDT
		assert.Equal(t, want.Pool.BlockNumber, first.BlockNumber)
		assert.Equal(t, want.Pool.Reserves, first.Reserves)

		n.logsOf = nil
		next, err := tr.GetNewPoolState(t.Context(), first, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		assertState(t, want.Pool, next)
		assert.Equal(t, [][2]hexutil.Uint64{{n.Head.Number - 63, n.Head.Number}}, n.logsOf)

		// a reorg took the block of the last read back
		n.hash, n.logsOf = common.Hash{2}, nil
		next, err = tr.GetNewPoolState(t.Context(), next, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		assertState(t, want.Pool, next)
		// only the last blocks are asked again: a pruned node refuses the logs since the pair's creation
		assert.Equal(t, [][2]hexutil.Uint64{{n.Head.Number - 4, n.Head.Number}}, n.logsOf)

		// a node behind the last read
		n.Head.Number--
		behind, err := tr.GetNewPoolState(t.Context(), next, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		assert.Equal(t, next, behind)
		assert.Equal(t, 1, n.proxied, "the pair's own code is read once")
	}

	// a query of logs refused for another reason than its span ends the read: halves would be refused too
	for _, refusal := range []string{"header not found", "429 Too Many Requests: limit exceeded",
		"Your app has exceeded its compute units per second capacity", "project ID request rate exceeded"} {
		n := newNode(t)
		n.maxSpan, n.logErr = 1000, refusal
		_, err := n.tracker(t).GetNewPoolState(t.Context(), created, pool.GetNewPoolStateParams{})
		assert.ErrorContains(t, err, refusal)
		assert.Equal(t, 1, n.asked, refusal)
	}

	// other code behind the beacon: the pair is refused with the first query of logs, whatever span the node answers
	n := newNode(t)
	tr := n.tracker(t)
	n.code, n.maxSpan = hexutil.Bytes{2}, 1000
	created.Extra = want.Pool.Extra
	refused, err := tr.GetNewPoolState(t.Context(), created, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.Equal(t, 1, n.asked)
	_, err = NewPoolSimulator(refused)
	assert.ErrorIs(t, err, ErrStateMissing)

	// a pair whose own code is not the beacon proxy is refused the same way, and not remembered as refused
	n = newNode(t)
	tr = n.tracker(t)
	proxy := n.Proxy
	n.Proxy, n.maxSpan = hexutil.Bytes{2}, 1000
	refused, err = tr.GetNewPoolState(t.Context(), created, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.Equal(t, 1, n.asked)
	_, err = NewPoolSimulator(refused)
	assert.ErrorIs(t, err, ErrStateMissing)
	n.Proxy = proxy
	read, err := tr.GetNewPoolState(t.Context(), refused, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assertState(t, want.Pool, read)
	assert.Equal(t, 2, n.proxied)
}

func assertState(t *testing.T, want, got entity.Pool) {
	var w, g Extra
	require.NoError(t, json.Unmarshal([]byte(want.Extra), &w))
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &g))
	require.Equal(t, w.State, g.State)
}
