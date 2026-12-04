package unipoolv3

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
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
// it is never quoted from an older read. It loses its log scan too: a later read starts from the pair's creation.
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
			tracked.Extra = `{"state":{},"codehash":"` + sdk.ImplementationCodehash + `","logScan":{"block":` +
				strconv.FormatUint(node.rec.Block, 10) + `,"hash":"` + arbitrumBlockHash + `","ticks":[5]}}`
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

// The hashes of the recorded blocks (their headers in tracker_*.json) and of two earlier Ethereum blocks
// (tracker_ethereum_headers.json), as the chain holds them.
const (
	arbitrumBlockHash    = "0x173a9ababa5e9714dfbdec75a1e7e1a2e013f6acc139808561a3e2e2e3788e3f"
	ethereumBlockHash    = "0x04e97ebe304ba9e1ecb987232678dc0ec464a231f13bd5cb4add66e15c8aa931"
	ethereumHash26529000 = "0x4a99b406980b47946a0b7ae0bfa3ceef2e474478484b245fa5325b0c18f48def"
	ethereumHash26529700 = "0x47017917de1a6e546444491c41d7fe7e5a8088480142c82d1ade617d49e5ab7c"
)

func extraOf(t *testing.T, p entity.Pool) Extra {
	t.Helper()
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	return extra
}

func creationBlockOf(t *testing.T, p entity.Pool) uint64 {
	t.Helper()
	var static StaticExtra
	require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &static))
	return static.CreationBlock
}

// ticksNamed is every tick the recorded logs of blocks up to block name: the log scan a read at that block keeps.
func ticksNamed(t *testing.T, node *nodeServer, pair string, block uint64) []int32 {
	t.Helper()
	logs, err := tracker.ParseLogs(mustMarshal(t, node.logs))
	require.NoError(t, err)
	var upTo []tracker.Log
	for _, l := range logs {
		if l.BlockNumber <= block {
			upTo = append(upTo, l)
		}
	}
	ticks, err := tracker.TicksOfLogs(tracker.MustAddress(pair), upTo)
	require.NoError(t, err)
	return ticks
}

func withLogScan(t *testing.T, p entity.Pool, scan logScanDoc) entity.Pool {
	t.Helper()
	p.Extra = string(mustMarshal(t, Extra{LogScan: &scan}))
	p.BlockNumber = scan.Block
	return p
}

// The pool keeps how far its pair's logs were read: the first read covers the pair's whole history, the next one only
// the blocks since, less the overlap, and leaves the same pool. Through a node that refuses spans wider than 1 000
// blocks too. The calls each read costs are logged.
func TestPoolTracker_ReadsOnlyTheLogsSinceTheLastRead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		rpc, hash string
		logIndex  int
		maxSpan   uint64
	}{
		{"testdata/tracker_ethereum_usdc_usdt_26531378.json", ethereumBlockHash, 0, 0},
		{"testdata/tracker_ethereum_usdc_usdt_26531378.json", ethereumBlockHash, 0, 1000},
		{"testdata/tracker_arbitrum_usdt0_weth_529457618.json", arbitrumBlockHash, 1, 0},
		{"testdata/tracker_arbitrum_usdt0_weth_529457618.json", arbitrumBlockHash, 1, 1000},
	} {
		t.Run(c.rpc+"/"+strconv.FormatUint(c.maxSpan, 10), func(t *testing.T) {
			t.Parallel()
			node := newNodeServer(t, c.rpc, c.maxSpan)
			tr := node.tracker(t)
			tracked := trackedPool(t, c.logIndex)
			creation := creationBlockOf(t, tracked)

			first, err := tr.GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			calls1, spans1, refused1 := node.counts()
			requireTiling(t, spans1, creation, first.BlockNumber, c.maxSpan)
			assert.Equal(t, &logScanDoc{Block: first.BlockNumber, Hash: c.hash,
				Ticks: ticksNamed(t, node, tracked.Address, first.BlockNumber)}, extraOf(t, first).LogScan)

			second, err := tr.GetNewPoolState(context.Background(), first, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			calls2, spans2, refused2 := node.counts()
			assert.Equal(t, [][2]uint64{{first.BlockNumber + 1 - logOverlapBlocks, first.BlockNumber}}, spans2)
			assert.Zero(t, refused2)
			assert.Equal(t, 2, calls2["eth_getBlockByNumber"], "the latest header and the scanned block header")
			assert.Equal(t, first, second)

			t.Logf("%d blocks of history, node cap %d: first read %d calls (%d eth_getLogs, %d refused), next read "+
				"%d calls (%d eth_getLogs)", first.BlockNumber-creation+1, c.maxSpan, total(calls1),
				calls1["eth_getLogs"], refused1, total(calls2), calls2["eth_getLogs"])
		})
	}
}

// A pool whose log scan ends at an earlier block the chain still holds is read from there, less the overlap: the
// scan's ticks and the logs since give the pool a read since the pair's creation gives, state and scan alike. At
// 26529000 the logs of 26529683 come after the scan; at 26529700 the overlap reads them again.
func TestPoolTracker_ResumesTheScanOfAnEarlierBlock(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/tracker_ethereum_headers.json")
	require.NoError(t, err)
	var headers []json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &headers))
	node := newNodeServer(t, "testdata/tracker_ethereum_usdc_usdt_26531378.json", 0, headers...)
	tr := node.tracker(t)
	tracked := trackedPool(t, 0)
	full, err := tr.GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	node.counts()
	allTicks := extraOf(t, full).LogScan.Ticks

	for _, c := range []struct {
		block      uint64
		hash       string
		fewerTicks bool
	}{{26529000, ethereumHash26529000, true}, {26529700, ethereumHash26529700, false}} {
		scanned := ticksNamed(t, node, tracked.Address, c.block)
		assert.Equal(t, c.fewerTicks, len(scanned) < len(allTicks), "block %d", c.block)
		got, err := tr.GetNewPoolState(context.Background(),
			withLogScan(t, tracked, logScanDoc{Block: c.block, Hash: c.hash, Ticks: scanned}), pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		_, spans, _ := node.counts()
		assert.Equal(t, [][2]uint64{{c.block + 1 - logOverlapBlocks, full.BlockNumber}}, spans, "block %d", c.block)
		assert.Equal(t, full.Extra, got.Extra, "block %d", c.block)
		assert.Equal(t, full.BlockNumber, got.BlockNumber)
		assert.Equal(t, full.Reserves, got.Reserves)
	}
}

// A pool whose log scan cannot be resumed is read from the pair's creation block: a reorg took the scanned block back
// (the chain holds another hash at its height), the node has no such block, or the scan names no block hash.
func TestPoolTracker_ReadsTheWholeHistoryAgain(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/tracker_ethereum_headers.json")
	require.NoError(t, err)
	var headers []json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &headers))
	node := newNodeServer(t, "testdata/tracker_ethereum_usdc_usdt_26531378.json", 0, headers...)
	tr := node.tracker(t)
	tracked := trackedPool(t, 0)
	creation := creationBlockOf(t, tracked)
	full, err := tr.GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	node.counts()

	for _, c := range []struct {
		name    string
		scan    logScanDoc
		headers int
	}{
		{"reorg", logScanDoc{Block: 26529000, Hash: ethereumHash26529700}, 2},
		{"unknown block", logScanDoc{Block: 26530000, Hash: ethereumHash26529000}, 2},
		{"no block hash", logScanDoc{Block: 26529000, Hash: "0x4a99"}, 1},
	} {
		got, err := tr.GetNewPoolState(context.Background(), withLogScan(t, tracked, c.scan), pool.GetNewPoolStateParams{})
		require.NoError(t, err, c.name)
		calls, spans, _ := node.counts()
		assert.Equal(t, [][2]uint64{{creation, full.BlockNumber}}, spans, c.name)
		assert.Equal(t, c.headers, calls["eth_getBlockByNumber"], c.name)
		assert.Equal(t, full.Extra, got.Extra, c.name)
	}
}

// A node whose latest block is below the pool's log scan is behind the one the pool was read from: the pool is left
// as it is, and nothing but the two headers is read.
func TestPoolTracker_SkipsANodeBehindTheScan(t *testing.T) {
	t.Parallel()
	node := newNodeServer(t, "testdata/tracker_arbitrum_usdt0_weth_529457618.json", 0)
	tracked := withLogScan(t, trackedPool(t, 1), logScanDoc{Block: 529457620, Hash: arbitrumBlockHash})
	got, err := node.tracker(t).GetNewPoolState(context.Background(), tracked, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.Equal(t, tracked, got)
	calls, _, _ := node.counts()
	assert.Equal(t, map[string]int{"eth_getBlockByNumber": 2}, calls)
}

// The bounds of the resumed log query, on the state reader itself: with no overlap, a scan that ends at the block
// read leaves nothing to query; an overlap reaching below the pair's creation block starts the query there. Either
// way the snapshot is the one a read since the creation block gives.
func TestReadSince_QueryBounds(t *testing.T) {
	t.Parallel()
	node := newNodeServer(t, "testdata/tracker_ethereum_usdc_usdt_26531378.json", 0)
	client, err := rpc.DialHTTP(node.URL)
	require.NoError(t, err)
	defer client.Close()
	cfg, err := testConfig().trackerConfig()
	require.NoError(t, err)
	tracked := trackedPool(t, 0)
	ref := tracker.PairRef{Address: tracker.MustAddress(tracked.Address), CreationBlock: creationBlockOf(t, tracked)}
	full, _, err := tracker.Read(context.Background(), batchRPC{client: client}, cfg, ref, tracker.AtTag("latest"))
	require.NoError(t, err)
	node.counts()

	noOverlap := *cfg
	noOverlap.LogOverlap = 0
	snap, stats, err := tracker.ReadSince(context.Background(), batchRPC{client: client}, &noOverlap, ref,
		tracker.AtTag("latest"), &full.Scan)
	require.NoError(t, err)
	calls, _, _ := node.counts()
	assert.Zero(t, calls["eth_getLogs"])
	assert.Equal(t, full.Block.Number+1, stats.LogsFrom)
	assert.True(t, reflect.DeepEqual(full, snap))

	wide := *cfg
	wide.LogOverlap = full.Block.Number - ref.CreationBlock + 1000
	snap, stats, err = tracker.ReadSince(context.Background(), batchRPC{client: client}, &wide, ref,
		tracker.AtTag("latest"), &full.Scan)
	require.NoError(t, err)
	_, spans, _ := node.counts()
	assert.Equal(t, [][2]uint64{{ref.CreationBlock, full.Block.Number}}, spans)
	assert.Equal(t, ref.CreationBlock, stats.LogsFrom)
	assert.True(t, reflect.DeepEqual(full, snap))
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}
