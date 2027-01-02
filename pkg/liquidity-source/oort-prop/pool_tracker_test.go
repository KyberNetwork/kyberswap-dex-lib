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
	otherExecutor = "0x000000000000000000000000000000000000000b"
	testExecutor  = "0x8f10b468b06c6fd214b65f87778827f7d113f996"
)

type fixture struct {
	tracker        *PoolTracker
	client         *ethrpc.Client
	state          map[string]map[string]map[string]string
	logs           map[uint64][]types.Log
	height         uint64
	calls, headers int
	ms             bool
	hash           common.Hash
	ancestorHashes map[uint64]common.Hash
	mevTaxBps      byte
	permissions    map[string]string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return fixtureFrom(t, "testdata")
}

func fixtureFrom(t *testing.T, dir string) *fixture {
	t.Helper()
	f := &fixture{height: 102, ms: true, logs: make(map[uint64][]types.Log)}
	f.setPermissions(testExecutor, 1, 0)
	data, err := os.ReadFile(dir + "/bootstrap.json")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &f.state))
	data, err = os.ReadFile(dir + "/blocks.jsonl")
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

func (f *fixture) blockHash(height uint64) common.Hash {
	if height == f.height && f.hash != (common.Hash{}) {
		return f.hash
	}
	if hash, ok := f.ancestorHashes[height]; ok {
		return hash
	}
	return common.HexToHash(hexutil.EncodeUint64(height))
}

// Headers below latest must follow parent hashes. All state calls must be pinned.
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
	hash := f.blockHash(f.height)
	height := hexutil.EncodeUint64(f.height)
	for _, q := range requests {
		f.calls++
		var result any
		if q.Method == "eth_getBlockByNumber" {
			f.headers++
			if string(q.Params[0]) != `"latest"` {
				return nil, fmt.Errorf("unpinned ancestor request")
			}
			header := map[string]any{"number": height, "hash": hash, "parentHash": f.blockHash(f.height - 1), "timestamp": "0x3ea"}
			if f.ms {
				header["timestampMs"] = hexutil.EncodeUint64(1002600)
			}
			result = header
		} else if q.Method == "eth_getBlockByHash" {
			var requested common.Hash
			if err := json.Unmarshal(q.Params[0], &requested); err != nil {
				return nil, err
			}
			for h := f.height - 1; h > 0; h-- {
				if f.blockHash(h) == requested {
					result = map[string]any{"number": hexutil.EncodeUint64(h), "hash": requested, "parentHash": f.blockHash(h - 1)}
					break
				}
			}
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
			if strings.HasPrefix(call.Data, "0x1d1d63d9") || strings.HasPrefix(call.Data, "0xc093fec1") {
				if call.To != pairAddress {
					return nil, fmt.Errorf("wrong target %s", call.To)
				}
				flag, ok := f.permissions[call.Data]
				if !ok {
					continue
				} // Omit this response from the JSON-RPC batch.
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
	f.ancestorHashes = map[uint64]common.Hash{102: fork.BlockHash}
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

func TestValuedDepositReplay(t *testing.T) {
	for _, tc := range []struct {
		dir   string
		first int
	}{
		{"testdata", 102},
		{"testdata/1590d50", 100},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			f := fixtureFrom(t, tc.dir)
			want := f.bootstrap(t)
			p := emptyPool(t, want)
			calls := f.calls
			expected, err := os.ReadFile(tc.dir + "/expected.txt")
			require.NoError(t, err)
			rows := strings.Split(strings.TrimSpace(string(expected)), "\n")
			require.Len(t, rows, 108-tc.first)
			for height := 100; height <= 107; height++ {
				logs := f.logs[uint64(height)]
				if height == 100 && tc.first == 100 {
					// Match the legacy starting point. The empty snapshot already
					// includes deployment, initial oracle and exemption settings.
					logs = slices.Concat(logs[7:9], logs[10:])
					require.Equal(t, newFixture(t).logs[100], logs)
				}
				if height == 105 {
					// No callback. The simulator must enforce the stored deadline.
					require.Empty(t, logs)
					require.Equal(t, uint64(104), p.BlockNumber)
					params := pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}}
					params.EntityPool.Tokens = []*entity.PoolToken{{Address: "a"}, {Address: "b"}}
					_, err := NewPoolSimulator(params)
					require.ErrorIs(t, err, errQuoteUnavailable)
				} else {
					p, err = f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: logs})
					require.NoError(t, err)
					require.Equal(t, calls, f.calls, "RPC at block %d", height)
					require.Equal(t, uint64(height), p.BlockNumber)
				}
				if height == 102 {
					require.Equal(t, want, p)
				}
				if height < tc.first {
					continue
				}
				e := readExtra(t, p)
				if height == 105 {
					require.LessOrEqual(t, e.ExpiresAtMs, e.timeAt(105))
					e.Snapshot.Oracle = e.Oracle.quote(105)
				}
				fees := e.Snapshot.Fees
				growth := uint256.Int(fees.FeeGrowth) // Rust stores the raw two's complement word.
				line := rows[height-tc.first]
				row := strings.Fields(line)
				require.Len(t, row, 11)
				require.Equal(t, row[:7], []string{p.Reserves[0], p.Reserves[1], fees.TotalUnits.Dec(), fees.ProtocolUnits.Dec(),
					fees.TotalShares.Dec(), fees.ProtocolWeight.Dec(), growth.Dec()}, "block %d", height)
				c, err := prepareCurve(e.Snapshot)
				require.NoError(t, err)
				for i, value := range row[7:] {
					checkQuote(t, &c, i < 2, i%2 == 0, uint256.Int{100_000_000}, *uint256.MustFromDecimal(value), line)
				}
			}
		})
	}
}

func TestValuedDepositReplayDirect(t *testing.T) {
	f := newFixture(t)
	start := emptyPool(t, f.bootstrap(t))
	deposit := event{name: "Deposited", indexed: words{{1}, {1}}, data: words{{100}, {100}, {0}}}
	valued := event{name: "SingleDepositValued", indexed: words{{1}, {1}}, data: words{{0}, {100}, {0}, {100}}}
	e := readExtra(t, start)
	e.Rates = []uint16{8000}
	require.NoError(t, e.transaction([]event{deposit, valued}))
	require.Equal(t, uint256.Int{100}, e.Snapshot.Reserve0)
	require.Zero(t, e.Snapshot.Reserve1)
	require.Equal(t, uint256.Int{100}, e.Snapshot.Fees.TotalShares)

	// A direct entry uses payment atoms, has no fee and cannot follow an allocation.
	fees := event{name: "FeesAllocated", data: words{{}, {}, {}}}
	charged := valued
	charged.data = words{{0}, {100}, {1}, {99}}
	for _, logs := range [][]event{{valued}, {fees, deposit, valued}, {deposit, charged}} {
		e := readExtra(t, start)
		e.Rates = []uint16{8000}
		require.Error(t, e.transaction(logs))
	}
}

// PairPool 1590d50 SingleDeposit.t.sol, testSingleDepositProtocolRebateWithZeroGrowth
// and testSingleDepositSubUnitConversion. Both have zero growth, with opposite signs.
func TestValuedDepositReplayZeroGrowth(t *testing.T) {
	f := newFixture(t)
	start := emptyPool(t, f.bootstrap(t))
	t.Run("protocol rebate", func(t *testing.T) {
		e := readExtra(t, start)
		e.Rates = []uint16{8000}
		funded := *uint256.MustFromDecimal("51922968585348276285304963292200960000000000000000")
		debit := *uint256.MustFromDecimal("50758150467348787586134808420627019606773465")
		fee := *new(uint256.Int).Neg(uint256.NewInt(97_756_641_906_780))
		require.NoError(t, e.transaction([]event{
			{name: "ProtocolFunded", data: words{funded, {1e12}, {}}},
			{name: "FeesAllocated", data: words{{}, {}, debit}},
			{name: "Deposited", indexed: words{{1}, {1}}, data: words{{10_000_977_566}, {}, {1e10}}},
			{name: "SingleDepositValued", indexed: words{{1}, {}}, data: words{{1e8}, {1e18}, fee, {1_000_097_756_500_000_000}}},
		}))
		require.Zero(t, e.Snapshot.Fees.FeeGrowth)
		require.Equal(t, sub(funded, debit), e.Snapshot.Fees.ProtocolUnits)
		require.Equal(t, uint256.Int{1e12}, e.Snapshot.Reserve0)
		require.Equal(t, uint256.Int{1e10}, e.Snapshot.Reserve1)
	})
	t.Run("projected output rounds to zero", func(t *testing.T) {
		e := readExtra(t, start)
		e.Rates = []uint16{8000}
		e.Snapshot.Decimals0 = 18
		funded := *uint256.MustFromDecimal("519229685853482762853049632922009600000000000000000000000")
		earned := *uint256.MustFromDecimal("3072728637958072217360877094103184889425890")
		payment := *uint256.MustFromDecimal("400000000000000000000000000")
		claim := *uint256.MustFromDecimal("399999999980273798000000000")
		require.NoError(t, e.transaction([]event{
			{name: "ProtocolFunded", data: words{funded, {1e19}, {1}}},
			{name: "FeesAllocated", data: words{{}, {}, earned}},
			{name: "Deposited", indexed: words{{1}, {1}}, data: words{{199_999_999_989_940_821}, {2e17}, {}}},
			{name: "SingleDepositValued", indexed: words{{1}, {1}}, data: words{{2e9}, payment, {118_357_201_902_311}, claim}},
		}))
		require.Equal(t, add(funded, earned), e.Snapshot.Fees.ProtocolUnits)
		require.Equal(t, uint256.Int{10_200_000_000_000_000_000}, e.Snapshot.Reserve0)
		require.Equal(t, uint256.Int{1}, e.Snapshot.Reserve1)
	})
}

func TestValuedDepositReplayReconciliation(t *testing.T) {
	f := fixtureFrom(t, "testdata/1590d50")
	want := f.bootstrap(t)
	start := emptyPool(t, want)
	reconcile := func(t *testing.T, logs []types.Log) {
		t.Helper()
		before := f.headers
		got, err := f.tracker.GetNewPoolState(t.Context(), start, pool.GetNewPoolStateParams{Logs: logs})
		require.NoError(t, err)
		require.Equal(t, before+1, f.headers)
		require.Equal(t, want, got)
	}
	// Deployment includes DiamondCut, which must still force a full bootstrap.
	reconcile(t, f.logs[100])
	reconcile(t, f.logs[100][4:5])
	legacy := newFixture(t)
	prefix := slices.Concat(legacy.logs[100], f.logs[101], f.logs[102][:7])
	reconcile(t, prefix)
	reordered := slices.Concat(prefix, f.logs[102][7:])
	last := len(reordered) - 1
	reordered[last].Index, reordered[last-1].Index = reordered[last-1].Index, reordered[last].Index
	reconcile(t, reordered)
	for name, corrupt := range map[string]func(*types.Log){
		"id":                     func(l *types.Log) { l.Topics[1][31]++ },
		"side":                   func(l *types.Log) { l.Topics[2][31] = 0 },
		"address":                func(l *types.Log) { l.Address = common.Address{1} },
		"topic":                  func(l *types.Log) { l.Topics[0][0] ^= 1 },
		"transaction":            func(l *types.Log) { l.TxHash = common.Hash{1} },
		"truncated":              func(l *types.Log) { l.Data = l.Data[:127] },
		"price":                  func(l *types.Log) { clear(l.Data[:32]) },
		"payment":                func(l *types.Log) { l.Data[63]++ },
		"allocation without fee": func(l *types.Log) { clear(l.Data[64:96]) },
		"empty claim":            func(l *types.Log) { clear(l.Data[96:]) },
		"claim above credit":     func(l *types.Log) { copy(l.Data[96:], l.Data[32:64]) },
		"credit overflow":        func(l *types.Log) { clear(l.Data[64:96]); l.Data[64] = 0x80 },
	} {
		t.Run(name, func(t *testing.T) {
			log := f.logs[102][7]
			log.Topics, log.Data = slices.Clone(log.Topics), slices.Clone(log.Data)
			corrupt(&log)
			reconcile(t, append(prefix, log))
		})
	}
}

func TestVirtualSwapSideMismatch(t *testing.T) {
	f := newFixture(t)
	want := f.bootstrap(t)
	for _, tc := range []struct {
		name  string
		start entity.Pool
		logs  []types.Log
		index int
	}{
		{"deposit", emptyPool(t, want), slices.Concat(f.logs[100], f.logs[101], f.logs[102]), len(f.logs[100]) + len(f.logs[101]) + 6},
		{"withdrawal", want, slices.Clone(f.logs[103][1:4]), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.height = 105
			// Keep the virtual swap and its signed fee valid, invert only the net transfer.
			log := &tc.logs[tc.index]
			log.Data = slices.Clone(log.Data)
			copy(log.Data[64:], log.Data[32:64])
			clear(log.Data[32:64])
			before := f.headers
			_, err := f.tracker.GetNewPoolState(t.Context(), tc.start, pool.GetNewPoolStateParams{Logs: tc.logs})
			require.NoError(t, err)
			require.Equal(t, before+1, f.headers)
		})
	}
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
		return types.Log{
			BlockNumber: at, BlockHash: common.BigToHash(new(big.Int).SetUint64(at)),
			Address: common.HexToAddress(oracleAddress), Topics: []common.Hash{event.ID}, Data: raw,
		}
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
	f.ancestorHashes = map[uint64]common.Hash{103: common.HexToHash(h.Hash)}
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
		f.mevTaxBps = tc.mevTaxBps
		if tc.notExempt {
			f.setPermissions(testExecutor, 0, 0)
		}
		var err error
		f.tracker, err = NewPoolTracker(&Config{Executors: []string{testExecutor}, MinPriorityFeeCapWei: tc.minWei}, f.client)
		require.NoError(t, err)
		f.setCap(tc.capWei)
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
	f.setPermissions(testExecutor, 0, 0)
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

// Neither aggregate can be reconstructed from a single sender's event.
func TestExemptionByLog(t *testing.T) {
	for _, name := range []string{"PriorityGuardExemptionSet", "MevTaxExemptionSet", "DiamondCut"} {
		t.Run(name, func(t *testing.T) {
			f := fixtureFrom(t, "testdata/1590d50")
			f.setPermissions(testExecutor, 1, 1)
			p := f.bootstrap(t)
			f.height = 104
			f.state["0x68"] = f.state["0x66"]
			log := types.Log{
				Address: common.HexToAddress(pairAddress), BlockNumber: 103, BlockHash: common.Hash{1},
				Topics: []common.Hash{pairABI.Events[name].ID, common.HexToHash(testExecutor)},
				Data:   common.Hash{}.Bytes(),
			}
			if name == "DiamondCut" {
				log.Topics = log.Topics[:1]
				log.Data = f.logs[100][4].Data
			}
			params := pool.GetNewPoolStateParams{
				Logs:         []types.Log{log},
				BlockHeaders: map[uint64]entity.BlockHeader{103: {Hash: log.BlockHash.Hex()}},
			}
			// A matching live header and revocation at 103 do not guarantee
			// that the RPC head at 104 descends from them.
			before := f.calls
			got, err := f.tracker.GetNewPoolState(t.Context(), p, params)
			require.ErrorIs(t, err, errInvalidSnapshot)
			require.Equal(t, p, got)
			require.Equal(t, before+1, f.calls)
			params.BlockHeaders[103] = entity.BlockHeader{Hash: f.blockHash(103).Hex()}
			got, err = f.tracker.GetNewPoolState(t.Context(), p, params)
			require.ErrorIs(t, err, errInvalidSnapshot)
			require.Equal(t, p, got)
			params.BlockHeaders = nil
			got, err = f.tracker.GetNewPoolState(t.Context(), p, params)
			require.ErrorIs(t, err, errInvalidSnapshot)
			require.Equal(t, p, got)

			params.Logs[0].BlockHash = common.Hash{}
			got, err = f.tracker.GetNewPoolState(t.Context(), p, params)
			require.ErrorIs(t, err, errInvalidSnapshot)
			require.Equal(t, p, got)
			params.BlockHeaders = map[uint64]entity.BlockHeader{103: {Hash: log.BlockHash.Hex()}}
			f.ancestorHashes = map[uint64]common.Hash{103: log.BlockHash}
			f.setPermissions(testExecutor, 0, 0)
			got, err = f.tracker.GetNewPoolState(t.Context(), p, params)
			require.NoError(t, err)
			require.Equal(t, f.height, got.BlockNumber)
			require.False(t, readExtra(t, got).AllPriorityExempt)
			require.False(t, readExtra(t, got).AllMevExempt)
		})
	}
	for _, topic := range []string{
		"0x4ade850e28c6249f255f6bc1933d849b18340e3daad2eccbc604c40ad45bea78",
		"0x741d5a11e4ce0a9b1fb109d1303923019a4e3f4424d74f247938e529bd6844d5",
	} {
		f := newFixture(t)
		f.setPermissions(testExecutor, 0, 0)
		p := f.bootstrap(t)
		before := f.headers
		f.setPermissions(testExecutor, 1, 1)
		f.height = 105
		log := types.Log{
			Address: common.HexToAddress(pairAddress), BlockNumber: 103, BlockHash: common.HexToHash("0x67"),
			Topics: []common.Hash{common.HexToHash(topic), common.HexToHash(testExecutor)},
			Data:   common.BigToHash(big.NewInt(1)).Bytes(),
		}
		got, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: []types.Log{log}})
		require.NoError(t, err)
		require.Equal(t, before+1, f.headers)
		e := readExtra(t, got)
		require.True(t, e.AllPriorityExempt)
		require.True(t, e.AllMevExempt)
		require.False(t, quotes(t, got), "refreshed oracle is stale")
	}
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

func permissionCall(selector, address string) string {
	return selector + "000000000000000000000000" + address[2:]
}

func (f *fixture) setPermissions(address string, priority, mev byte) {
	if f.permissions == nil {
		f.permissions = map[string]string{}
	}
	f.permissions[permissionCall("0x1d1d63d9", address)] = fmt.Sprintf("0x%064x", priority)
	f.permissions[permissionCall("0xc093fec1", address)] = fmt.Sprintf("0x%064x", mev)
}

func (f *fixture) setCap(capWei uint64) {
	slots := f.state["0x66"][oracleAddress]
	slot := withCap(*new(uint256.Int).SetBytes32(common.FromHex(slots["0x3"])), capWei)
	slots["0x3"] = common.Hash(slot.Bytes32()).Hex()
}

func TestExecutorPolicy(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		capWei                                   uint64
		taxBps, aPriority, aMev, bPriority, bMev byte
		allowed                                  bool
	}{
		{"split", 29_999_999, 100, 1, 0, 0, 1, false},
		{"cap alone", 30_000_000, 100, 1, 0, 0, 1, false},
		{"cap with MEV exemption", 30_000_000, 100, 1, 1, 0, 1, true},
		{"below cap", 29_999_999, 100, 1, 1, 0, 1, false},
		{"priority only", 29_999_999, 100, 1, 1, 1, 0, false},
		{"all exempt", 29_999_999, 100, 1, 1, 1, 1, true},
		{"no tax below cap", 29_999_999, 0, 0, 0, 1, 0, false},
		{"no tax at cap", 30_000_000, 0, 0, 0, 1, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			var err error
			f.tracker, err = NewPoolTracker(&Config{Executors: []string{testExecutor, otherExecutor}}, f.client)
			require.NoError(t, err)
			f.setCap(tc.capWei)
			f.mevTaxBps = tc.taxBps
			f.setPermissions(testExecutor, tc.aPriority, tc.aMev)
			f.setPermissions(otherExecutor, tc.bPriority, tc.bMev)
			p := f.bootstrap(t)
			calls := f.calls
			p.Tokens = []*entity.PoolToken{{Address: "a"}, {Address: "b"}}
			sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
			require.NoError(t, err)
			for _, tokens := range [][2]string{{"a", "b"}, {"b", "a"}} {
				amount := uint256.Int{100_000_000}
				out, outErr := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokens[0], Amount: amount}, TokenOut: tokens[1]})
				in, inErr := sim.CalcAmtIn(pool.CalcAmtInParams{TokenIn: tokens[0], TokenAmountOut: pool.TokenAmt{Token: tokens[1], Amount: amount}})
				if tc.allowed {
					require.NoError(t, outErr)
					require.NoError(t, inErr)
					require.False(t, out.TokenAmountOut.Amount.IsZero())
					require.False(t, in.TokenAmountIn.Amount.IsZero())
				} else {
					require.ErrorIs(t, outErr, errQuoteUnavailable)
					require.ErrorIs(t, inErr, errQuoteUnavailable)
					require.Nil(t, out)
					require.Nil(t, in)
				}
			}
			require.Equal(t, calls, f.calls)
		})
	}
}

func TestPolicyRefreshFailure(t *testing.T) {
	for _, selector := range []string{"0x1d1d63d9", "0xc093fec1"} {
		for name, raw := range map[string]string{
			"missing": "", "empty": "0x", "short": "0x01", "invalid": fmt.Sprintf("0x%064x", 2), "long": fmt.Sprintf("0x%0128x", 1),
		} {
			t.Run(selector+"/"+name, func(t *testing.T) {
				f := newFixture(t)
				p := f.bootstrap(t)
				f.height = 105
				var err error
				f.tracker, err = NewPoolTracker(&Config{Executors: []string{testExecutor, otherExecutor}}, f.client)
				require.NoError(t, err)
				// A negative result for the first executor must not hide a bad second result.
				f.setPermissions(otherExecutor, 0, 0)
				f.setPermissions(testExecutor, 1, 1)
				key := permissionCall(selector, testExecutor)
				if raw == "" {
					delete(f.permissions, key)
				} else {
					f.permissions[key] = raw
				}
				got, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
				require.Error(t, err)
				require.Equal(t, p, got)
			})
		}
	}
}

func TestExecutorPolicyRefresh(t *testing.T) {
	f := newFixture(t)
	f.setCap(30_000_000)
	f.setPermissions(testExecutor, 1, 1)
	f.setPermissions(otherExecutor, 0, 0)
	p := f.bootstrap(t)
	require.True(t, quotes(t, p))
	// Already delivered logs normally take the no-op fast path.
	params := pool.GetNewPoolStateParams{Logs: f.logs[102]}
	refresh := func(executors []string, threshold uint64, reload, allowed bool) {
		t.Helper()
		before := f.headers
		tracker, err := NewPoolTracker(&Config{Executors: executors, MinPriorityFeeCapWei: threshold}, f.client)
		require.NoError(t, err)
		p, err = tracker.GetNewPoolState(t.Context(), p, params)
		require.NoError(t, err)
		require.Equal(t, reload, f.headers > before)
		require.Equal(t, allowed, quotes(t, p))
	}
	refresh([]string{testExecutor, otherExecutor, testExecutor}, 0, true, true)
	refresh([]string{otherExecutor, common.HexToAddress(testExecutor).Hex()}, 30_000_000, false, true)
	refresh([]string{otherExecutor, testExecutor}, 30_000_001, true, false)
	refresh([]string{testExecutor}, 30_000_001, true, true)
}

func TestPolicySameHeightFork(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	require.True(t, quotes(t, p))
	f.setPermissions(testExecutor, 0, 0)
	fork := f.logs[102][0]
	fork.BlockHash = common.Hash{1}
	f.hash = fork.BlockHash
	got, err := f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{Logs: []types.Log{fork}})
	require.NoError(t, err)
	require.False(t, quotes(t, got))
	require.Equal(t, f.hash, readExtra(t, got).BlockHash)
	// A replacement may be visible only in the supplied predecessor header.
	f.height = 105
	f.hash = common.HexToHash("0x69")
	f.ancestorHashes = map[uint64]common.Hash{102: fork.BlockHash}
	got, err = f.tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{
		Logs: f.logs[103], BlockHeaders: map[uint64]entity.BlockHeader{102: {Hash: fork.BlockHash.Hex()}},
	})
	require.NoError(t, err)
	require.False(t, readExtra(t, got).AllPriorityExempt)
}

func TestPolicyForkLaggingRPC(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	require.True(t, quotes(t, p))
	old := f.logs[102][0]
	replacement := old
	replacement.BlockHash = common.Hash{1}
	old.Removed = true
	// Even a newer head can be on the displaced branch. Only a linked
	// replacement may publish fresh policy, including several blocks later.
	f.state["0x67"] = f.state["0x66"]
	for name, params := range map[string]pool.GetNewPoolStateParams{
		"removed":     {Logs: []types.Log{old}},
		"replacement": {Logs: []types.Log{replacement}},
		"predecessor": {Logs: f.logs[103], BlockHeaders: map[uint64]entity.BlockHeader{102: {Hash: replacement.BlockHash.Hex()}}},
	} {
		for _, h := range []uint64{102, 103, 105} {
			t.Run(fmt.Sprintf("%s/%d", name, h), func(t *testing.T) {
				f.height = h
				f.ancestorHashes = nil
				f.setPermissions(testExecutor, 1, 0)
				got, err := f.tracker.GetNewPoolState(t.Context(), p, params)
				require.Error(t, err)
				require.Equal(t, p, got)
				// Logs at 103 require a head at least that high.
				if h == 102 && name == "predecessor" {
					return
				}
				f.ancestorHashes = map[uint64]common.Hash{102: replacement.BlockHash}
				f.setPermissions(testExecutor, 0, 0)
				fresh, err := f.tracker.GetNewPoolState(t.Context(), p, params)
				require.NoError(t, err)
				require.Equal(t, h, fresh.BlockNumber)
				require.False(t, readExtra(t, fresh).AllPriorityExempt)
			})
		}
	}
}

func TestPolicyForkUnverified(t *testing.T) {
	f := newFixture(t)
	p := f.bootstrap(t)
	old := f.logs[102][0]
	replacement := old
	replacement.BlockHash = common.Hash{1}
	params := pool.GetNewPoolStateParams{Logs: []types.Log{replacement}}
	check := func() {
		t.Helper()
		got, err := f.tracker.GetNewPoolState(t.Context(), p, params)
		require.ErrorIs(t, err, errInvalidSnapshot)
		require.Equal(t, p, got)
	}
	f.height = 105
	f.ancestorHashes = map[uint64]common.Hash{103: {}}
	check()
	// Never walk an unbounded interval to validate old fork evidence.
	f.height = 135
	before := f.calls
	check()
	require.Equal(t, before+1, f.calls)
	// An inconsistent header cannot erase the replacement log at the cached height.
	f.height = 105
	f.ancestorHashes = nil
	params.BlockHeaders = map[uint64]entity.BlockHeader{102: {Hash: old.BlockHash.Hex()}}
	check()
}
