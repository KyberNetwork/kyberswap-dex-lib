package unipool

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	utilabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The tracker against a node that answers what the arbitrum node answered to one refresh of the WETH/USD₮0 pair
// (recorded by TestTrackerLive_RecordRPC), with one answer changed per case: a getter that reverts or does not
// decode, or a vault that reverts every call as it does once upgraded to UniPoolPause.

const wethUsdt0RPCFixture = "testdata/arbitrum_weth_usdt0_rpc.json"

// rpcRecording is what a node answered to one refresh, keyed as testutil.RecordedCalls keys calls.
type rpcRecording struct {
	// Head is eth_blockNumber, the block every read is pinned to.
	Head uint64 `json:"head"`
	// MulticallBlock is Multicall3's block.number at Head: on Arbitrum, the L1 block.
	MulticallBlock uint64 `json:"multicallBlock"`
	Timestamp      uint64 `json:"timestamp"`
	// Calls are the eth_calls, those of a multicall one by one: "<to> <calldata>" -> returned data.
	Calls map[string]string `json:"calls"`
	// Storage are the eth_getStorageAt reads: "<address> <slot>" -> value.
	Storage map[string]string `json:"storage"`
}

func callKey(to common.Address, data []byte) string {
	return hexutil.Encode(to[:]) + " " + hexutil.Encode(data)
}

func storageKey(address common.Address, slot common.Hash) string {
	return hexutil.Encode(address[:]) + " " + slot.Hex()
}

type rpcRequest struct {
	ID     json.RawMessage   `json:"id"`
	Method string            `json:"method"`
	Params []json.RawMessage `json:"params"`
}

type rpcResponse struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type callArgs struct {
	To    common.Address `json:"to"`
	Data  *hexutil.Bytes `json:"data"`
	Input *hexutil.Bytes `json:"input"`
}

func (c callArgs) calldata() []byte {
	if in := cmp.Or(c.Input, c.Data); in != nil {
		return *in
	}
	return nil
}

type multicallCall struct {
	Target   common.Address
	CallData []byte
}

type multicallResult struct {
	Success    bool
	ReturnData []byte
}

// recordCall adds an eth_call and its answer to rec, the calls of a multicall one by one.
func (rec *rpcRecording) recordCall(args callArgs, result []byte) error {
	data := args.calldata()
	method, err := utilabi.Multicall3ABI.MethodById(data)
	if args.To != testutil.Multicall3 || err != nil ||
		method.Name != "aggregate" && method.Name != "tryAggregate" && method.Name != "tryBlockAndAggregate" {
		rec.Calls[callKey(args.To, data)] = hexutil.Encode(result)
		return nil
	}
	in, err := method.Inputs.Unpack(data[4:])
	if err != nil {
		return err
	}
	calls := *abi.ConvertType(in[len(in)-1], new([]multicallCall)).(*[]multicallCall)
	out, err := method.Outputs.Unpack(result)
	if err != nil {
		return err
	}
	var results []multicallResult
	switch method.Name {
	case "tryAggregate":
		results = *abi.ConvertType(out[0], new([]multicallResult)).(*[]multicallResult)
	case "aggregate":
		for _, ret := range out[1].([][]byte) {
			results = append(results, multicallResult{Success: true, ReturnData: ret})
		}
	default:
		results = *abi.ConvertType(out[2], new([]multicallResult)).(*[]multicallResult)
	}
	for i, c := range calls {
		if results[i].Success {
			rec.Calls[callKey(c.Target, c.CallData)] = hexutil.Encode(results[i].ReturnData)
		}
	}
	return nil
}

// rpcRecorder records what a node answers into rec.
type rpcRecorder struct {
	mu  sync.Mutex
	rec *rpcRecording
	err error
}

func (r *rpcRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	resp, err := testutil.RetryOn429{}.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	answer, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(answer))

	var reqs []rpcRequest
	var resps []rpcResponse
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		err = json.Unmarshal(body, &reqs)
		if err == nil {
			err = json.Unmarshal(answer, &resps)
		}
	} else {
		reqs, resps = make([]rpcRequest, 1), make([]rpcResponse, 1)
		err = json.Unmarshal(body, &reqs[0])
		if err == nil {
			err = json.Unmarshal(answer, &resps[0])
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.err = err
		return resp, nil
	}
	for _, q := range reqs {
		for _, a := range resps {
			if !bytes.Equal(q.ID, a.ID) || len(a.Error) > 0 {
				continue
			}
			var result hexutil.Bytes
			switch q.Method {
			case "eth_call":
				var args callArgs
				if err := json.Unmarshal(q.Params[0], &args); err != nil {
					r.err = err
				} else if err := json.Unmarshal(a.Result, &result); err != nil {
					r.err = err
				} else if err := r.rec.recordCall(args, result); err != nil {
					r.err = err
				}
			case "eth_getStorageAt":
				var address common.Address
				var slot common.Hash
				if err := json.Unmarshal(q.Params[0], &address); err != nil {
					r.err = err
				} else if err := json.Unmarshal(q.Params[1], &slot); err != nil {
					r.err = err
				} else if err := json.Unmarshal(a.Result, &result); err != nil {
					r.err = err
				} else {
					r.rec.Storage[storageKey(address, slot)] = hexutil.Encode(result)
				}
			}
		}
	}
	return resp, nil
}

// replayNode is a node at rec.Head that answers eth_call through respond (a multicall call by call, reporting
// rec.MulticallBlock as its block) and eth_getStorageAt through storage. It fails the test on a read at another
// block.
type replayNode struct {
	t       *testing.T
	rec     *rpcRecording
	respond func(to common.Address, data []byte) (bool, []byte)
	storage func(key string) (string, bool)
}

func (n *replayNode) answer(q rpcRequest) map[string]any {
	reply := map[string]any{"jsonrpc": "2.0", "id": q.ID}
	head := hexutil.EncodeUint64(n.rec.Head)
	switch q.Method {
	case "eth_blockNumber":
		reply["result"] = head
	case "eth_call":
		var args callArgs
		var tag string
		require.NoError(n.t, json.Unmarshal(q.Params[0], &args))
		require.NoError(n.t, json.Unmarshal(q.Params[1], &tag))
		assert.Equal(n.t, head, tag, "a read not pinned to the head")
		ret, _, err := testutil.Multicall(args.To, args.calldata(), n.rec.MulticallBlock, n.rec.Timestamp,
			n.respond)
		if err != nil {
			reply["error"] = map[string]any{"code": 3, "message": "execution reverted"}
		} else {
			reply["result"] = hexutil.Encode(ret)
		}
	case "eth_getStorageAt":
		var address common.Address
		var slot common.Hash
		var tag string
		require.NoError(n.t, json.Unmarshal(q.Params[0], &address))
		require.NoError(n.t, json.Unmarshal(q.Params[1], &slot))
		require.NoError(n.t, json.Unmarshal(q.Params[2], &tag))
		assert.Equal(n.t, head, tag, "a read not pinned to the head")
		if value, ok := n.storage(storageKey(address, slot)); ok {
			reply["result"] = value
		} else {
			reply["error"] = map[string]any{"code": -32000, "message": "missing trie node"}
		}
	default:
		n.t.Errorf("unexpected %s", q.Method)
		reply["error"] = map[string]any{"code": -32601, "message": "method not found"}
	}
	return reply
}

func (n *replayNode) client() *ethrpc.Client {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(n.t, err)
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			var reqs []rpcRequest
			require.NoError(n.t, json.Unmarshal(body, &reqs))
			replies := make([]map[string]any, len(reqs))
			for i, q := range reqs {
				replies[i] = n.answer(q)
			}
			_ = json.NewEncoder(w).Encode(replies)
			return
		}
		var q rpcRequest
		require.NoError(n.t, json.Unmarshal(body, &q))
		_ = json.NewEncoder(w).Encode(n.answer(q))
	}))
	n.t.Cleanup(server.Close)
	return ethrpc.New(server.URL).SetMulticallContract(testutil.Multicall3)
}

func loadRecording(t *testing.T) *rpcRecording {
	t.Helper()
	raw, err := os.ReadFile(wethUsdt0RPCFixture)
	require.NoError(t, err)
	var rec rpcRecording
	require.NoError(t, json.Unmarshal(raw, &rec))
	return &rec
}

// replayTracker is a tracker reading from the recording, through respond and storage when set.
func replayTracker(t *testing.T, rec *rpcRecording, respond func(common.Address, []byte) (bool, []byte),
	storage func(string) (string, bool)) *PoolTracker {
	t.Helper()
	if respond == nil {
		respond = testutil.RecordedCalls(t, rec.Calls)
	}
	if storage == nil {
		storage = func(key string) (string, bool) {
			value, ok := rec.Storage[key]
			assert.True(t, ok, "storage not recorded: %s", key)
			return value, ok
		}
	}
	node := &replayNode{t: t, rec: rec, respond: respond, storage: storage}
	tracker, err := NewPoolTracker(&Config{DexID: DexType, FactoryAddress: uniPoolArbFactoryAddr}, node.client())
	require.NoError(t, err)
	return tracker
}

// pairCreatedWethUsdt0 is the PairCreated log of the arbitrum WETH/USD₮0 pair: L2 block 446846201, tx 0x184a54b0….
func pairCreatedWethUsdt0(t *testing.T) *entity.Pool {
	t.Helper()
	f, err := NewPoolFactory(&Config{DexID: DexType, FactoryAddress: uniPoolArbFactoryAddr})
	require.NoError(t, err)
	p, err := f.DecodePoolCreated(types.Log{
		Address: common.HexToAddress(uniPoolArbFactoryAddr),
		Topics: []common.Hash{uniPoolFactoryABI.Events[factoryEventPairCreated].ID,
			common.BytesToHash(common.HexToAddress(arbWETHAddr).Bytes()),
			common.BytesToHash(common.HexToAddress(arbUSDTAddr).Bytes())},
		Data: common.FromHex("0x0000000000000000000000006ce2b09bb578137130e17a0476a6adcf0ac7b0da" +
			"0000000000000000000000000000000000000000000000000000000000000002"),
		BlockNumber: 446846201,
	})
	require.NoError(t, err)
	return p
}

// trackedWethUsdt0 is the pool after a refresh from the recording.
func trackedWethUsdt0(t *testing.T, rec *rpcRecording) entity.Pool {
	t.Helper()
	p, err := replayTracker(t, rec, nil, nil).GetNewPoolState(context.Background(), *pairCreatedWethUsdt0(t),
		pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	return p
}

// A pool found from its PairCreated log holds the log's L2 block. On Arbitrum a multicall's block.number is the L1
// block, far below it: the tracker reads at eth_blockNumber, pins every read to it, and stores it.
func TestTrackerReplay_ReadsAtTheChainHead(t *testing.T) {
	t.Parallel()
	rec := loadRecording(t)
	created := pairCreatedWethUsdt0(t)
	require.Less(t, rec.MulticallBlock, created.BlockNumber)
	require.Greater(t, rec.Head, created.BlockNumber)

	p := trackedWethUsdt0(t, rec)
	assert.Equal(t, rec.Head, p.BlockNumber)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	require.NotNil(t, extra.Lending)
	assert.False(t, extra.Lending.VaultPaused)
	// Kyber reads as reserves what a swap can take out: the reserves less the tokens lent out of the pair
	assert.Equal(t, entity.PoolReserves{new(uint256.Int).Sub(extra.Reserve0, extra.TotalBorrowed0).Dec(),
		new(uint256.Int).Sub(extra.Reserve1, extra.TotalBorrowed1).Dec()}, p.Reserves)
	assert.Positive(t, extra.TotalBorrowed0.Sign())
	assert.Positive(t, extra.TotalBorrowed1.Sign())

	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	assert.Equal(t, []string(p.Reserves), []string{sim.GetReserves()[0].String(), sim.GetReserves()[1].String()})
}

// faultyCall answers key as a reverted call (revert), or as a call that answered data its ABI cannot decode.
func faultyCall(t *testing.T, rec *rpcRecording, key string, answer *string) func(common.Address, []byte) (bool,
	[]byte) {
	recorded := testutil.RecordedCalls(t, rec.Calls)
	return func(to common.Address, data []byte) (bool, []byte) {
		if callKey(to, data) != key {
			return recorded(to, data)
		}
		if answer == nil {
			return false, nil
		}
		return true, common.FromHex(*answer)
	}
}

// A getter that reverts or answers what its ABI cannot decode fails the refresh: the pool keeps its last state
// instead of a zero in that getter's place (a zero tolerance refuses every swap, zero fees or borrowed over-quote).
// Only the vault's getYieldAccumulator may revert: that is a vault that reverts every swap (see below).
func TestTrackerReplay_FailedReadKeepsTheState(t *testing.T) {
	t.Parallel()
	rec := loadRecording(t)
	tracked := trackedWethUsdt0(t, rec)
	yieldAccumulator := hexutil.Encode(uniPoolVaultABI.Methods[vaultMethodGetYieldAccumulator].ID)

	// the refresh of a tracked pool reads all but the vault and Aave pool addresses, read once
	var mu sync.Mutex
	used := map[string]bool{}
	recorded := testutil.RecordedCalls(t, rec.Calls)
	_, err := replayTracker(t, rec, func(to common.Address, data []byte) (bool, []byte) {
		mu.Lock()
		used[callKey(to, data)] = true
		mu.Unlock()
		return recorded(to, data)
	}, nil).GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
	require.NoError(t, err)

	empty, short := "0x", "0x"+strings.Repeat("ff", 31)
	for key, answer := range rec.Calls {
		from := tracked
		if !used[key] {
			from = *pairCreatedWethUsdt0(t)
		}
		probe := strings.Contains(key, " "+yieldAccumulator)
		for _, fault := range []struct {
			name   string
			answer *string
		}{{"reverts", nil}, {"answers nothing", &empty}, {"answers 31 bytes", &short}} {
			if probe && fault.answer == nil {
				continue
			}
			if len(common.FromHex(answer)) == 0 && fault.answer == &empty {
				continue
			}
			tracker := replayTracker(t, rec, faultyCall(t, rec, key, fault.answer), nil)
			p, err := tracker.GetNewPoolState(context.Background(), from, pool.GetNewPoolStateParams{})
			require.Error(t, err, "%s %s", key, fault.name)
			assert.Equal(t, from, p, "%s %s", key, fault.name)
		}
	}
	for key := range rec.Storage {
		tracker := replayTracker(t, rec, nil, func(k string) (string, bool) {
			value, ok := rec.Storage[k]
			return value, ok && k != key
		})
		p, err := tracker.GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
		require.Error(t, err, key)
		assert.Equal(t, tracked, p, key)
	}
}

// A pause upgrades the vault proxy to UniPoolPause: every call to the vault reverts, and every swap reverts in
// updateState, which calls vault.getYieldAccumulator. The refresh succeeds with the pool flagged, Kyber reads no
// reserves, and the simulator refuses it; the refresh after the unpause makes it swappable again.
func TestTrackerReplay_VaultRevertsEverySwap(t *testing.T) {
	pinNow(t, int64(loadRecording(t).Timestamp))
	rec := loadRecording(t)
	tracked := trackedWethUsdt0(t, rec)
	var static StaticExtra
	require.NoError(t, json.Unmarshal([]byte(tracked.StaticExtra), &static))
	vault := common.HexToAddress(static.Vault)
	recorded := testutil.RecordedCalls(t, rec.Calls)
	paused := replayTracker(t, rec, func(to common.Address, data []byte) (bool, []byte) {
		if to == vault {
			return false, nil
		}
		return recorded(to, data)
	}, nil)

	p, err := paused.GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	assert.True(t, extra.Lending.VaultPaused)
	assert.Equal(t, entity.PoolReserves{"0", "0"}, p.Reserves)
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	assert.Equal(t, "0", sim.GetReserves()[0].String())
	for _, dir := range [][2]string{{arbWETHAddr, arbUSDTAddr}, {arbUSDTAddr, arbWETHAddr}} {
		_, err := quoteOut(sim, dir[0], dir[1], big.NewInt(1e6))
		assert.ErrorIs(t, err, ErrVaultPaused)
		_, err = quoteIn(sim, dir[0], dir[1], big.NewInt(1e3))
		assert.ErrorIs(t, err, ErrVaultPaused)
	}

	p, err = replayTracker(t, rec, nil, nil).GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.Equal(t, tracked.Extra, p.Extra)
	assert.Equal(t, tracked.Reserves, p.Reserves)

	// a pool not tracked yet reads the vault's Aave pool: the vault reverting fails the refresh, and the pool
	// stays as discovered, with no reserves
	created := pairCreatedWethUsdt0(t)
	p, err = paused.GetNewPoolState(context.Background(), *created, pool.GetNewPoolStateParams{})
	require.Error(t, err)
	assert.Equal(t, *created, p)
}
