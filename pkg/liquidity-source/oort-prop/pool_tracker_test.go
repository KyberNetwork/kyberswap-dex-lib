package oortprop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	pairAddress   = "0x796f2974e3c1af763252512dd6d521e9e984726c"
	oracleAddress = "0x756e0562323adcda4430d6cb456d9151f605290b"
	testExecutor  = "0x8f10b468b06c6fd214b65f87778827f7d113f996"
)

type fixture struct {
	tracker        *PoolTracker
	client         *ethrpc.Client
	state          map[string]map[string]map[string]string
	logs           map[uint64][]types.Log
	height         uint64
	calls, headers int
	ms, notExempt  bool
	mevTaxBps      byte
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{height: 102, ms: true, logs: make(map[uint64][]types.Log)}
	data, err := os.ReadFile("testdata/bootstrap.json")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &f.state))
	data, err = os.ReadFile("testdata/blocks.jsonl")
	require.NoError(t, err)
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte{'\n'}) {
		var b struct {
			Number hexutil.Uint64
			Hash   common.Hash
			Logs   []types.Log
		}
		require.NoError(t, json.Unmarshal(line, &b))
		for i := range b.Logs {
			b.Logs[i].BlockNumber = uint64(b.Number)
			b.Logs[i].BlockHash = b.Hash
		}
		f.logs[uint64(b.Number)] = b.Logs
	}
	c, err := rpc.DialOptions(t.Context(), "http://fixture.invalid", rpc.WithHTTPClient(&http.Client{Transport: f}))
	require.NoError(t, err)
	t.Cleanup(c.Close)
	f.client = ethrpc.NewWithClient(ethclient.NewClient(c))
	f.tracker, err = NewPoolTracker(&Config{Executors: []string{testExecutor}}, f.client)
	require.NoError(t, err)
	return f
}

// All methods except the latest header must be pinned, including slot 3 and every LP page.
func (f *fixture) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	batch := body[0] == '['
	if !batch {
		body = fmt.Appendf(nil, "[%s]", body)
	}
	var requests []struct {
		ID     int
		Method string
		Params []json.RawMessage
	}
	if err := json.Unmarshal(body, &requests); err != nil {
		return nil, err
	}
	if len(requests) > 32 {
		return nil, fmt.Errorf("oversized page")
	}
	replies := []any{}
	hash := common.HexToHash(hexutil.EncodeUint64(f.height))
	height := hexutil.EncodeUint64(f.height)
	for _, q := range requests {
		f.calls++
		var result any
		if q.Method == "eth_getBlockByNumber" {
			f.headers++
			header := map[string]any{"number": height, "hash": hash, "timestamp": "0x3ea"}
			if f.ms {
				header["timestampMs"] = hexutil.EncodeUint64(1002600)
			}
			result = header
		} else {
			var pin rpc.BlockNumberOrHash
			if json.Unmarshal(q.Params[len(q.Params)-1], &pin) != nil || !pin.RequireCanonical || pin.BlockHash == nil || *pin.BlockHash != hash {
				return nil, fmt.Errorf("wrong pin %s", q.Params)
			}
			var call struct{ To, Data string }
			switch q.Method {
			case "eth_call":
				if err := json.Unmarshal(q.Params[0], &call); err != nil {
					return nil, err
				}
			case "eth_getStorageAt":
				if err := json.Unmarshal(q.Params[0], &call.To); err != nil {
					return nil, err
				}
				if err := json.Unmarshal(q.Params[1], &call.Data); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("unexpected method %s", q.Method)
			}
			result = f.state[height][strings.ToLower(call.To)][call.Data]
			if strings.HasPrefix(call.Data, "0x1d1d63d9") {
				var flag common.Hash
				if !f.notExempt {
					flag[31] = 1
				}
				result = flag
			}
			if call.Data == "0x49f202cb" {
				var tax [96]byte
				tax[95] = f.mevTaxBps
				result = hexutil.Bytes(tax[:])
			}
		}
		replies = append(replies, map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result})
	}
	slices.Reverse(replies)
	var response any = replies
	if !batch {
		response = replies[0]
	}
	out, err := json.Marshal(response)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(out))}, nil
}

func (f *fixture) bootstrap(t *testing.T) entity.Pool {
	t.Helper()
	p, err := f.tracker.GetNewPoolState(t.Context(), entity.Pool{Address: pairAddress}, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	return p
}

func readExtra(t *testing.T, p entity.Pool) Extra {
	t.Helper()
	var e Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &e))
	return e
}

func TestDiscovery(t *testing.T) {
	f := newFixture(t)
	for _, addresses := range [][]string{nil, {"bad"}, {common.Address{}.Hex()}, {pairAddress, common.HexToAddress(pairAddress).Hex()}} {
		_, err := NewPoolsListUpdater(&Config{Pools: addresses}, f.client)
		require.Error(t, err)
	}
	state := f.state["0x66"][pairAddress]
	state["0x0dfe1681"] = fmt.Sprintf("0x%064x", 0xbeef)
	state["0xd21220a7"] = fmt.Sprintf("0x%064x", 0xabcd)
	l, err := NewPoolsListUpdater(&Config{DexID: "test", Pools: []string{common.HexToAddress(pairAddress).Hex()}}, f.client)
	require.NoError(t, err)
	ps, meta, err := l.GetNewPools(t.Context(), []byte("null"))
	require.NoError(t, err)
	require.Len(t, ps, 1)
	require.Equal(t, pairAddress, ps[0].Address)
	require.Equal(t, "test", ps[0].Exchange)
	require.Equal(t, entity.PoolReserves{"0", "0"}, ps[0].Reserves)
	require.Equal(t, []*entity.PoolToken{{Address: fmt.Sprintf("0x%040x", 0xbeef), Swappable: true}, {Address: fmt.Sprintf("0x%040x", 0xabcd), Swappable: true}}, ps[0].Tokens)
	require.Equal(t, 2, f.calls-f.headers)
	more, _, err := l.GetNewPools(t.Context(), meta)
	require.NoError(t, err)
	require.Empty(t, more)
}

func TestReplay(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	calls := f.calls
	expected, err := os.ReadFile("testdata/expected.txt")
	require.NoError(t, err)
	for i, line := range strings.Split(strings.TrimSpace(string(expected)), "\n") {
		height := uint64(i + 102)
		if height != 102 && height != 105 {
			logs := slices.Clone(f.logs[height])
			slices.Reverse(logs)
			p, err = f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{
				Logs:         append(logs, logs[0], types.Log{}),
				BlockHeaders: map[uint64]entity.BlockHeader{106: {Timestamp: 1003}},
			})
			require.NoError(t, err)
			repeat, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: logs})
			require.NoError(t, err)
			require.Equal(t, p, repeat)
		}
		row := strings.Fields(line)
		e := readExtra(t, p)
		if height != 105 {
			require.Equal(t, height, p.BlockNumber)
		}
		require.Equal(t, entity.PoolReserves(row[:2]), p.Reserves)
		fees := e.Snapshot.Fees
		require.Equal(t, row[2:7], []string{fees.TotalUnits.Dec(), fees.ProtocolUnits.Dec(), fees.TotalShares.Dec(), fees.ProtocolWeight.Dec(), fees.FeeGrowth.Dec()})
		deadline := int64(1003000)
		if height >= 106 {
			deadline += 800
		}
		require.Equal(t, deadline, e.ExpiresAtMs)
		c, err := prepareCurve(e.Snapshot)
		require.NoError(t, err)
		if height == 105 {
			// No callback for this block. Only the stored routing deadline advances the check.
			require.LessOrEqual(t, e.ExpiresAtMs, int64(1003200))
			continue
		}
		for j, forward := range []bool{true, false} {
			q, err := c.quoteExactIn(forward, uint256.Int{100000000})
			if row[7+j*2] == "0" {
				require.Error(t, err)
				continue
			}
			require.NoError(t, err)
			require.Equal(t, row[7+j*2], q.AmountOut.Dec())
		}
	}
	require.Equal(t, calls, f.calls)
}

func TestRefresh(t *testing.T) {
	f := newFixture(t)
	f.ms = false
	p := f.bootstrap(t)
	require.Equal(t, int64(1002400), readExtra(t, p).ExpiresAtMs)
	require.NoError(t, f.tracker.SetDependenciesStored(&p, true))
	f.height = 105
	removed := f.logs[102][0]
	removed.Removed = true
	split := slices.Clone(f.logs[103])
	split[2].TxHash = common.Hash{1}
	wrong := slices.Clone(f.logs[103])
	wrong[2].Topics = slices.Clone(wrong[2].Topics)
	wrong[2].Topics[1] = common.Hash{1}
	splitIndex := slices.Clone(f.logs[103])
	splitIndex[2].TxIndex++
	fork := f.logs[102][0]
	fork.BlockHash = common.Hash{1}
	malformed := f.logs[103][6]
	malformed.Data = []byte{1}
	for _, logs := range [][]types.Log{
		nil, {{}}, {{}, {}}, // No events, including service placeholders.
		{removed}, {fork}, {malformed}, split, splitIndex, wrong,
		f.logs[103][1:2], f.logs[103][2:4],
		f.logs[104], // Skipping 103 leaves both legs of the next withdrawal inconsistent.
	} {
		before := f.headers
		fresh, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: logs})
		require.NoError(t, err)
		require.Equal(t, before+1, f.headers)
		require.Equal(t, uint64(105), fresh.BlockNumber)
		require.Zero(t, readExtra(t, fresh).Snapshot.Oracle)
		deps, stored, err := f.tracker.GetDependencies(t.Context(), fresh)
		require.NoError(t, err)
		require.True(t, stored)
		require.Equal(t, []string{oracleAddress}, deps)
	}
	// Never replace a newer pool with a lagging node, or return a partial snapshot.
	for _, logs := range [][]types.Log{f.logs[106], nil} {
		if logs == nil {
			delete(f.state["0x69"][pairAddress], fmt.Sprintf("0x99fbab88%064x", 3))
		}
		old, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: append(logs, removed)})
		require.Error(t, err)
		require.Equal(t, p, old)
		require.Equal(t, entity.PoolReserves{"31900000000", "2999101709989"}, old.Reserves)
	}
}

func emptyPool(t *testing.T, want entity.Pool) entity.Pool {
	t.Helper()
	e := readExtra(t, want)
	e.Snapshot.Fees = FeeState{}
	e.Snapshot.Reserve0, e.Snapshot.Reserve1 = uint256.Int{}, uint256.Int{}
	e.Snapshot.Oracle = OracleQuote{}
	e.Oracle = oracleState{Address: e.Oracle.Address, Delay: e.Oracle.Delay, Margin: e.Oracle.Margin, SpreadFactor: e.Oracle.SpreadFactor}
	e.Rates = []uint16{}
	e.Positions = map[uint64]*position{}
	e.AnchorMs = e.timeAt(99)
	e.AnchorBlock, e.PositionCount, e.ExpiresAtMs = 99, 0, 0
	e.BlockHash = common.HexToHash("0x63")
	p := entity.Pool{Address: pairAddress, BlockNumber: 99, Reserves: entity.PoolReserves{"0", "0"}}
	require.NoError(t, e.store(&p))
	return p
}

// Replay funding, the negative allocation, curve change, swap and one-sided
// deposit from the recorded receipts. They must reproduce every RPC field.
func TestReplayFromEmptyPool(t *testing.T) {
	f := newFixture(t)
	want := f.bootstrap(t)
	calls := f.calls
	p := emptyPool(t, want)
	logs := slices.Concat(f.logs[102], f.logs[100], f.logs[101])
	got, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: logs})
	require.NoError(t, err)
	require.Equal(t, calls, f.calls)
	require.Equal(t, want, got)
}

func TestMissingVirtualSwapAndAllocation(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	empty := emptyPool(t, p)
	f.height = 105
	want := f.bootstrap(t)
	for _, tc := range []struct {
		name  string
		start entity.Pool
		logs  []types.Log
	}{
		{"deposit", empty, slices.Concat(f.logs[100], f.logs[101], f.logs[102][:5], f.logs[102][6:7])},
		{"withdrawal", p, slices.Concat(f.logs[103][:1], f.logs[103][3:])},
		{"isolated withdrawal", p, f.logs[103][3:4]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := f.headers
			got, err := f.tracker.GetNewPoolState(t.Context(), tc.start, pool.GetNewPoolStateParams{Logs: tc.logs})
			require.NoError(t, err)
			require.Equal(t, before+1, f.headers)
			require.Equal(t, want, got)
		})
	}
}

func TestConversionFreePositions(t *testing.T) {
	f := newFixture(t)
	p := emptyPool(t, f.bootstrap(t))
	for _, second := range []uint64{0, 1} {
		e := readExtra(t, p)
		e.Rates = []uint16{0}
		// Initial deposit and a matched deposit. The second reserve may be empty.
		require.NoError(t, e.transaction([]event{
			{name: "Deposited", indexed: words{{1}, {1}}, data: words{{10}, {10}, {second}}},
			{name: "Deposited", indexed: words{{2}, {1}}, data: words{{10}, {10}, {second}}},
			// A single share pays zero of token1 even when both reserves are funded.
			{name: "Withdrawn", indexed: words{{1}}, data: words{{1}, {1}, {0}}},
		}))
		require.Equal(t, uint256.Int{19}, e.Snapshot.Reserve0)
		require.Equal(t, uint256.Int{2 * second}, e.Snapshot.Reserve1)
	}
}

func TestOracleReplacement(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	require.NoError(t, f.tracker.SetDependenciesStored(&p, true))
	f.height = 105
	const next = "0x000000000000000000000000000000000000abcd"
	state := f.state["0x69"]
	state[next] = state[oracleAddress]
	state[pairAddress]["0x7dc0d1d0"] = common.HexToHash(next).Hex()
	delete(state, oracleAddress)
	log := types.Log{BlockNumber: 103, Address: common.HexToAddress(pairAddress), Topics: []common.Hash{
		pairABI.Events["OracleSet"].ID, common.HexToHash(oracleAddress), common.HexToHash(next),
	}}
	got, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: []types.Log{log}})
	require.NoError(t, err)
	require.Equal(t, uint64(105), got.BlockNumber)
	deps, stored, err := f.tracker.GetDependencies(t.Context(), got)
	require.NoError(t, err)
	require.False(t, stored)
	require.Equal(t, []string{next}, deps)
}

func TestOracleControls(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	calls := f.calls
	now := readExtra(t, p)
	change := func(at uint64, name string, data ...any) types.Log {
		event := oracleABI.Events[name]
		raw, err := event.Inputs.NonIndexed().Pack(data...)
		require.NoError(t, err)
		return types.Log{BlockNumber: at, Address: common.HexToAddress(oracleAddress), Topics: []common.Hash{event.ID}, Data: raw}
	}
	apply := func(start entity.Pool, logs ...types.Log) entity.Pool {
		for i := range logs {
			logs[i].Index = uint(i)
		}
		next, err := f.tracker.GetNewPoolState(t.Context(), start, pool.GetNewPoolStateParams{Logs: logs})
		require.NoError(t, err)
		return next
	}
	denied := change(103, "ReaderSet", false)
	denied.Topics = append(denied.Topics, common.HexToHash(pairAddress))
	deniedPool := apply(p, denied)
	require.Zero(t, readExtra(t, deniedPool).Snapshot.Oracle)
	allowed := change(104, "ReaderSet", true)
	allowed.Topics = denied.Topics
	restored := readExtra(t, apply(deniedPool, allowed, change(104, "SpreadFactorSet", uint8(0))))
	require.Equal(t, OracleQuote{PriceE6: now.Oracle.Price}, restored.Snapshot.Oracle)
	require.Equal(t, now.ExpiresAtMs, restored.ExpiresAtMs)
	stale := readExtra(t, apply(p, change(105, "DecayFactorSet", uint8(37))))
	require.Zero(t, stale.Snapshot.Oracle)
	require.Equal(t, now.ExpiresAtMs, stale.ExpiresAtMs)
	limits := apply(p, change(103, "FreshnessLimitsSet", big.NewInt(5), now.Oracle.Margin))
	require.Zero(t, readExtra(t, limits).Snapshot.Oracle)
	update := f.logs[106][0]
	fresh := readExtra(t, apply(limits, update))
	require.NotZero(t, fresh.Snapshot.Oracle)
	require.Equal(t, int64(1004200), fresh.ExpiresAtMs)
	require.Equal(t, calls, f.calls)
}

func TestReconciliationRepairsMissingOperation(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	f.height = 105
	// DirectionPaused carries no balances that could reveal the missing exits.
	stale, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: f.logs[104][3:]})
	require.NoError(t, err)
	require.Equal(t, 1, f.headers)
	fixed, err := f.tracker.GetNewPoolState(t.Context(), stale, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.NotEqual(t, stale.Reserves, fixed.Reserves)
	require.Equal(t, entity.PoolReserves{"19472557164", "1889436282310"}, fixed.Reserves)
	require.Len(t, readExtra(t, fixed).Positions, 1)
}

// Exercise omitted and explicit null fields without rounding 64-bit coefficients.
func incompletePools(t *testing.T, p entity.Pool, path string) []entity.Pool {
	t.Helper()
	var extra map[string]any
	decoder := json.NewDecoder(strings.NewReader(p.Extra))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&extra))
	fields := extra
	parts := strings.Split(path, ".")
	for _, section := range parts[:len(parts)-1] {
		fields = fields[section].(map[string]any)
	}
	key := parts[len(parts)-1]
	require.Contains(t, fields, key)
	delete(fields, key)
	pools := []entity.Pool{p, p}
	for i := range pools {
		raw, err := json.Marshal(extra)
		require.NoError(t, err)
		pools[i].Extra = string(raw)
		fields[key] = nil
	}
	return pools
}

func TestIncompleteStaleOracle(t *testing.T) {
	f := newFixture(t)
	f.height = 105
	p := f.bootstrap(t)
	require.Zero(t, readExtra(t, p).Snapshot.Oracle)
	params := pool.GetNewPoolStateParams{Logs: slices.Concat(f.logs[106], f.logs[107])}
	calls := f.calls
	fresh, err := f.tracker.GetNewPoolState(t.Context(), p, params)
	require.NoError(t, err)
	require.Equal(t, calls, f.calls)
	require.Equal(t, uint16(4712), readExtra(t, fresh).Snapshot.Oracle.SpreadPPM)

	for _, key := range []string{"spreadFactor", "reader", "price", "sequence", "updatedBlock", "movementX8",
		"decayFactor", "targetBlockMargin", "blockDelay", "address"} {
		t.Run(key, func(t *testing.T) {
			for _, incomplete := range incompletePools(t, p, "oracle."+key) {
				// The node is still at 105, so reconciliation must fail atomically.
				before := f.headers
				got, err := f.tracker.GetNewPoolState(t.Context(), incomplete, params)
				require.Error(t, err)
				require.Equal(t, before+1, f.headers)
				require.Equal(t, incomplete, got)
			}
		})
	}
}

func TestBootstrapValidation(t *testing.T) {
	f := newFixture(t)
	state := f.state["0x66"][pairAddress]
	// Force two pages including retired IDs.
	state["0xe7702d05"] = fmt.Sprintf("0x%064x", 33)
	for id := 4; id <= 33; id++ {
		state[fmt.Sprintf("0x99fbab88%064x", id)] = fmt.Sprintf("0x%0192x", 0)
	}
	p := f.bootstrap(t)
	require.Equal(t, uint64(33), readExtra(t, p).PositionCount)
	state["0xd7f0d678"] = fmt.Sprintf("0x%064x", 0)
	old, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
	require.ErrorIs(t, err, errInvalidFees)
	require.Equal(t, p, old)
}

func TestHeaderForkAndIncompleteState(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	f.height = 105
	event := f.logs[103][6]
	h := entity.BlockHeader{Hash: common.HexToHash("0xcc").Hex()}
	got, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: []types.Log{event}, BlockHeaders: map[uint64]entity.BlockHeader{103: h}})
	require.NoError(t, err)
	require.Equal(t, uint64(105), got.BlockNumber)
	e := readExtra(t, p)
	e.Positions = nil
	require.NoError(t, e.store(&p))
	got, err = f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: []types.Log{event}})
	require.NoError(t, err)
	require.Equal(t, uint64(105), got.BlockNumber)
	require.Len(t, readExtra(t, got).Positions, 1)
}

func TestIncompletePricingFields(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	f.height = 105
	for _, key := range []string{
		"pauses", "decimals0", "decimals1", "pauses.paused", "pauses.zeroForOne", "pauses.oneForZero",
		"oracle.spreadPpm", "fees.feeGrowth",
	} {
		t.Run(key, func(t *testing.T) {
			for _, incomplete := range incompletePools(t, p, "snapshot."+key) {
				before := f.headers
				got, err := f.tracker.GetNewPoolState(t.Context(), incomplete, pool.GetNewPoolStateParams{Logs: f.logs[103]})
				require.NoError(t, err)
				require.Equal(t, before+1, f.headers)
				require.Equal(t, uint64(105), got.BlockNumber)
				var projection struct {
					Snapshot Snapshot `json:"snapshot"`
				}
				require.ErrorIs(t, json.Unmarshal([]byte(incomplete.Extra), &projection), errInvalidSnapshot)
			}
		})
	}
}

func TestMalformedSwapReconciles(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	f.height = 105
	calls := f.calls
	beforeSwap, err := f.tracker.GetNewPoolState(t.Context(), emptyPool(t, p), pool.GetNewPoolStateParams{
		Logs: slices.Concat(f.logs[100], f.logs[101]),
	})
	require.NoError(t, err)
	require.Equal(t, calls, f.calls)
	for _, tc := range []struct {
		name  string
		start entity.Pool
		group []types.Log
	}{
		{"swap", beforeSwap, f.logs[102][2:4]},
		{"virtual", p, f.logs[103][1:4]},
	} {
		// A valid swap uses its emitted price even when the cached oracle differs.
		calls := f.calls
		_, err := f.tracker.GetNewPoolState(t.Context(), tc.start, pool.GetNewPoolStateParams{Logs: tc.group})
		require.NoError(t, err)
		require.Equal(t, calls, f.calls)
		for i, field := range []string{"amountIn", "amountOut", "price", "fee"} {
			t.Run(tc.name+"/"+field, func(t *testing.T) {
				logs := slices.Clone(tc.group)
				logs[1].Data = slices.Clone(logs[1].Data)
				if field == "fee" {
					logs[1].Data[127] ^= 1
				} else {
					clear(logs[1].Data[32*i : 32*(i+1)])
				}
				before := f.headers
				got, err := f.tracker.GetNewPoolState(t.Context(), tc.start, pool.GetNewPoolStateParams{Logs: logs})
				require.NoError(t, err)
				require.Equal(t, before+1, f.headers)
				require.Equal(t, uint64(105), got.BlockNumber)
			})
		}
	}
}

// withCap rewrites the priority fee cap (bits 88..135) of an oracle slot.
func withCap(slot uint256.Int, capWei uint64) uint256.Int {
	var mask, shifted uint256.Int
	mask.Lsh(shifted.SetUint64(1<<48-1), 88)
	slot.And(&slot, mask.Not(&mask))
	return *slot.Or(&slot, shifted.Lsh(shifted.SetUint64(capWei), 88))
}

func quotes(t *testing.T, p entity.Pool) bool {
	t.Helper()
	p.Tokens = []*entity.PoolToken{{Address: "a"}, {Address: "b"}}
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	require.Equal(t, PoolMeta{BlockNumber: p.BlockNumber, ZeroForOne: true}, sim.GetMetaInfo("a", "b"))
	_, err = sim.CalcAmtOut(spend(*uint256.NewInt(1e6)))
	if err != nil {
		require.ErrorIs(t, err, errQuoteUnavailable)
	}
	return err == nil
}

// Both settings depend on the caller's tip, which the simulator cannot know: a
// tip above the cap reverts unless exempt, and a MEV tax shrinks the output.
func TestTipDependentSettings(t *testing.T) {
	for _, tc := range []struct {
		notExempt      bool
		capWei, minWei uint64
		mevTaxBps      byte
		quotes         bool
	}{
		{capWei: 1, quotes: true},
		{notExempt: true, capWei: 0},
		{notExempt: true, capWei: 26_450_000}, // short-lived caps seen on chain stay closed
		{notExempt: true, capWei: defaultMinPriorityFeeCapWei - 1},
		{notExempt: true, capWei: defaultMinPriorityFeeCapWei, quotes: true},
		{notExempt: true, capWei: 1<<48 - 1, quotes: true},
		{notExempt: true, capWei: 99, minWei: 100},
		{notExempt: true, capWei: 100, minWei: 100, quotes: true},
		{capWei: 1<<48 - 1, mevTaxBps: 100},
	} {
		f := newFixture(t)
		f.notExempt, f.mevTaxBps = tc.notExempt, tc.mevTaxBps
		var err error
		f.tracker, err = NewPoolTracker(&Config{Executors: []string{testExecutor}, MinPriorityFeeCapWei: tc.minWei}, f.client)
		require.NoError(t, err)
		slots := f.state["0x66"][oracleAddress]
		slot := withCap(*new(uint256.Int).SetBytes32(common.FromHex(slots["0x3"])), tc.capWei)
		slots["0x3"] = common.Hash(slot.Bytes32()).Hex()
		require.Equal(t, tc.quotes, quotes(t, f.bootstrap(t)), "%+v", tc)
	}
	for _, executors := range [][]string{nil, {"bad"}, {common.Address{}.Hex()}} {
		_, err := NewPoolTracker(&Config{Executors: executors}, nil)
		require.Error(t, err)
	}
}

// Each publication carries its own cap, so a log alone must open and close the route.
func TestPriorityFeeCapByLog(t *testing.T) {
	f := newFixture(t)
	f.notExempt = true
	p := f.bootstrap(t)
	require.False(t, quotes(t, p))
	calls := f.calls
	update := f.logs[106][0]
	var slot uint256.Int
	slot.SetBytes32(update.Data)
	for i, capWei := range []uint64{defaultMinPriorityFeeCapWei, 1} {
		// A later publication needs a newer block and sequence (bits 40..87).
		var step uint256.Int
		next := withCap(slot, capWei)
		next.Add(&next, step.Lsh(step.SetUint64(uint64(i)), 40))
		next.Add(&next, step.Lsh(step.SetUint64(uint64(i)), 136))
		log := update
		log.BlockNumber += uint64(i)
		log.BlockHash = common.Hash{byte(i + 1)}
		log.Data = common.Hash(next.Bytes32()).Bytes()
		var err error
		p, err = f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: []types.Log{log}})
		require.NoError(t, err)
		require.Equal(t, capWei, readExtra(t, p).Oracle.PriorityFeeCapWei)
		require.Equal(t, capWei >= defaultMinPriorityFeeCapWei, quotes(t, p))
	}
	require.Equal(t, calls, f.calls)
}

// The exemption setter's event is outside the ABI, so it must force a full read.
func TestExemptionByLog(t *testing.T) {
	f := newFixture(t)
	f.notExempt = true
	p := f.bootstrap(t)
	require.False(t, readExtra(t, p).ExecutorExempt)
	f.notExempt, f.height = false, 105
	p, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: []types.Log{{
		Address: common.HexToAddress(pairAddress), BlockNumber: f.height,
		Topics: []common.Hash{
			common.HexToHash("0x4ade850e28c6249f255f6bc1933d849b18340e3daad2eccbc604c40ad45bea78"),
			common.HexToHash(testExecutor),
		},
		Data: common.BigToHash(big.NewInt(1)).Bytes(),
	}}})
	require.NoError(t, err)
	require.True(t, readExtra(t, p).ExecutorExempt)
}

// Turning the tax on or off between refreshes must take effect from the log.
func TestMevTaxEvent(t *testing.T) {
	f := newFixture(t)
	e := readExtra(t, f.bootstrap(t))
	for _, maxBps := range []uint64{100, 0} {
		require.NoError(t, e.transaction([]event{{name: "MevTaxConfigured", data: words{{1}, {1}, {maxBps}}}}))
		require.Equal(t, maxBps != 0, e.MevTaxed)
	}
}
