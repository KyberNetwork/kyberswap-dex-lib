package shared_test

import (
	"bytes"
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/kutils/klog"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/eclp"
	eclplazy "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/eclp/lazy"
	quantamm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/quant-amm"
	reclamm "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/reclamm"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/stable"
	stablelazy "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/stable/lazy"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/weighted"
	weightedlazy "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/weighted/lazy"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// klog.Log() lazily writes an unsynchronized global; initialize it before parallel tests race on it.
func init() { _ = klog.Log() }

type (
	testResult = struct {
		Success    bool
		ReturnData []byte
	}
	testCall = struct {
		Target   common.Address
		CallData []byte
	}
	testAggregate = struct {
		calls    []testCall
		override map[common.Address][]byte         // code override per address
		fields   map[common.Address]map[string]any // raw override fields per address, as sent
	}
)

var (
	testMulticallABI = lo.Must(abi.JSON(strings.NewReader(`[
 {"type":"function","name":"tryBlockAndAggregate","inputs":[{"name":"requireSuccess","type":"bool"},{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],"outputs":[{"name":"blockNumber","type":"uint256"},{"name":"blockHash","type":"bytes32"},{"name":"returnData","type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]}
]`)))

	getVaultExtensionData = []byte{0xb9, 0xa8, 0xef, 0xfa}
	vaultStubProbeData    = common.FromHex("0x76520013") // vaultStubProbe()
	testVaultExtension    = common.HexToAddress("0xd883460167db9a68b85ee0a3937b75a2b38d1b8e")
)

// fakeNode answers eth_call. getVaultExtension returns testVaultExtension; each aggregate answers only
// the Vault stub's probe, and every other inner call reverts unless answerCalls packs it an answer.
// rejectOverrides fails every eth_call that carries a state override; ignoreOverrides and wrongMagic
// answer the probe as a node that did not run the stub would. The probe is answered only when the
// request carried the Vault's code override.
type fakeNode struct {
	t                   *testing.T
	rejectOverrides     bool
	ignoreOverrides     bool
	wrongMagic          bool
	answerCalls         bool // answer inner calls with packed data instead of reverting them
	failAggregates      bool // record the request, then answer with an error
	failFirstAggregates int  // only the first N aggregates error; the next ones succeed
	failExtension       bool // getVaultExtension() errors

	extensionReads int
	plainCalls     int // eth_call without a state override
	rejected       int // eth_call refused for carrying a state override
	aggregates     []testAggregate
}

func (n *fakeNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var single map[string]any
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	require.NoError(n.t, dec.Decode(&single))

	var result any
	switch method, params := single["method"], single["params"].([]any); method {
	case "eth_call":
		input, _ := hexutil.Decode(params[0].(map[string]any)["input"].(string))
		if bytes.Equal(input, getVaultExtensionData) {
			n.extensionReads++
			if n.failExtension {
				writeRPCError(n.t, w, single["id"], "boom")
				return
			}
			result = hexutil.Encode(common.LeftPadBytes(testVaultExtension.Bytes(), 32))
			break
		}
		aggregate := testAggregate{}
		if len(params) > 2 {
			aggregate.override = map[common.Address][]byte{}
			aggregate.fields = map[common.Address]map[string]any{}
			for address, override := range params[2].(map[string]any) {
				fields := override.(map[string]any)
				code, err := hexutil.Decode(fields["code"].(string))
				require.NoError(n.t, err)
				aggregate.override[common.HexToAddress(address)] = code
				aggregate.fields[common.HexToAddress(address)] = fields
			}
		}
		switch {
		case aggregate.override != nil && n.rejectOverrides:
			n.rejected++
			writeRPCError(n.t, w, single["id"], "execution reverted: state override rejected")
			return
		case aggregate.override == nil:
			n.plainCalls++
		}
		m := testMulticallABI.Methods["tryBlockAndAggregate"]
		args := lo.Must(m.Inputs.Unpack(input[4:]))
		aggregate.calls = *abi.ConvertType(args[1], new([]testCall)).(*[]testCall)
		n.aggregates = append(n.aggregates, aggregate)
		if n.failAggregates || len(n.aggregates) <= n.failFirstAggregates {
			writeRPCError(n.t, w, single["id"], "boom")
			return
		}
		results := lo.Map(aggregate.calls, func(c testCall, _ int) testResult {
			if !bytes.Equal(c.CallData, vaultStubProbeData) {
				if n.answerCalls {
					return testResult{Success: true, ReturnData: answerCall(n.t, c.CallData)}
				}
				return testResult{}
			}
			if aggregate.override == nil || n.ignoreOverrides {
				return testResult{}
			}
			magic := common.RightPadBytes([]byte("KyberSwapVaultStub"), 32)
			if n.wrongMagic {
				magic = bytes.Clone(magic)
				magic[31]++
			}
			return testResult{Success: true, ReturnData: magic}
		})
		result = hexutil.Encode(lo.Must(m.Outputs.Pack(big.NewInt(1), common.Hash{}, results)))
	default:
		writeRPCError(n.t, w, single["id"], "unsupported method "+method.(string))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	require.NoError(n.t, json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": single["id"], "result": result,
	}))
}

func writeRPCError(t *testing.T, w http.ResponseWriter, id any, message string) {
	require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32000, "message": message},
	}))
}

func startFakeNode(t *testing.T, node *fakeNode) *ethrpc.Client {
	server := httptest.NewServer(node)
	t.Cleanup(server.Close)
	return ethrpc.New(server.URL).
		SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
}

// answerCall packs a minimal successful answer for an inner refresh call: two tokens with balances
// for getPoolData, a v1 version string, zeros elsewhere.
func answerCall(t *testing.T, data []byte) []byte {
	t.Helper()
	for _, a := range []abi.ABI{shared.VaultExplorerABI, eclp.PoolABI, stable.PoolABI, weighted.PoolABI} {
		m, err := a.MethodById(data)
		if err != nil {
			continue
		}
		switch m.Name {
		case shared.VaultMethodGetPoolData:
			return lo.Must(m.Outputs.Pack(testPoolData().PoolData))
		case "version":
			return lo.Must(m.Outputs.Pack(`{"version":1}`))
		}
		args := make([]any, len(m.Outputs))
		for i, o := range m.Outputs {
			v := reflect.New(o.Type.GetType()).Elem()
			initZero(v)
			args[i] = v.Interface()
		}
		return lo.Must(m.Outputs.Pack(args...))
	}
	require.FailNow(t, "no ABI answers call "+hexutil.Encode(data))
	return nil
}

// initZero allocates the nil *big.Int fields a zero ABI value holds, so Pack does not dereference nil.
func initZero(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		initZero(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				initZero(v.Field(i))
			}
		}
	}
}

func testPoolData() shared.PoolDataRPC {
	var pd shared.PoolDataRPC
	pd.PoolData.Tokens = []common.Address{{1}, {2}}
	pd.PoolData.BalancesRaw = []*big.Int{big.NewInt(1), big.NewInt(2)}
	return pd
}

func frontierStub() *shared.VaultStub {
	return shared.NewVaultStub(valueobject.ChainIDBase, valueobject.ExchangeFrontierECLP)
}

// compiledVaultStub is abis/VaultStub.bin with its extension placeholder replaced: the code a refresh
// must run at the Vault.
func compiledVaultStub(t *testing.T, extension common.Address) []byte {
	t.Helper()
	runtime, err := os.ReadFile("abis/VaultStub.bin")
	require.NoError(t, err)
	template := common.FromHex(strings.TrimSpace(string(runtime)))
	placeholder := common.HexToAddress(shared.VaultStubExtensionPlaceholder).Bytes()
	require.Equal(t, 1, bytes.Count(template, placeholder))
	return bytes.Replace(template, placeholder, extension.Bytes(), 1)
}

// abis/VaultStub.bin is embedded compiled: it must be what VaultStub.sol builds to.
func TestVaultStubRuntimeIsWhatVaultStubSolCompilesTo(t *testing.T) {
	t.Parallel()
	solc, err := exec.LookPath("solc")
	if err != nil {
		t.Skip("solc is not installed")
	}
	out, err := exec.Command(solc, "--version").Output()
	require.NoError(t, err)
	if !strings.Contains(string(out), "Version: 0.8.20+") {
		t.Skipf("solc is not the 0.8.20 VaultStub.sol is pinned to: %s", out)
	}
	dir := t.TempDir()
	out, err = exec.Command(solc, "--evm-version", "paris", "--bin-runtime", "--overwrite", "-o", dir, "VaultStub.sol").CombinedOutput()
	require.NoError(t, err, string(out))
	compiled, err := os.ReadFile(filepath.Join(dir, "VaultStub.bin-runtime"))
	require.NoError(t, err)
	embedded, err := os.ReadFile("abis/VaultStub.bin")
	require.NoError(t, err)
	require.Equal(t, strings.TrimSpace(string(compiled)), strings.TrimSpace(string(embedded)))
}

func TestNewVaultStubOnlyForFrontier(t *testing.T) {
	t.Parallel()
	require.Nil(t, shared.NewVaultStub(valueobject.ChainIDBase, valueobject.ExchangeBalancerV3Weighted))
	require.NotNil(t, frontierStub())
}

func TestVaultStubIsSkippedForOtherExchanges(t *testing.T) {
	t.Parallel()
	node := &fakeNode{t: t}
	client := startFakeNode(t, node)

	stub := shared.NewVaultStub(valueobject.ChainIDBase, valueobject.ExchangeBalancerV3Weighted)
	require.Nil(t, stub)
	_, quoted, err := stub.TryBlockAndAggregate(context.Background(), client, client.R(), nil)
	require.NoError(t, err)
	require.True(t, quoted)
	require.Len(t, node.aggregates, 1)
	require.Nil(t, node.aggregates[0].override)
	require.Equal(t, 1, node.plainCalls)
	require.Zero(t, node.extensionReads)
	require.False(t, stub.Unread(&shared.RpcResult{}))
}

func TestVaultStubIsQuotedWhenTheNodeRunsIt(t *testing.T) {
	t.Parallel()
	node := &fakeNode{t: t}
	client := startFakeNode(t, node)
	vault := shared.Vault(valueobject.ChainIDBase, valueobject.ExchangeFrontierECLP)
	stub := frontierStub()

	for range 2 {
		_, quoted, err := stub.TryBlockAndAggregate(context.Background(), client, client.R(), nil)
		require.NoError(t, err)
		require.True(t, quoted)
		last := node.aggregates[len(node.aggregates)-1]
		require.Equal(t, map[common.Address][]byte{vault: compiledVaultStub(t, testVaultExtension)}, last.override)
		require.Len(t, last.calls, 1)
	}
	// The extension is read once per process, outside the refresh.
	require.Len(t, node.aggregates, 2)
	require.Zero(t, node.plainCalls)
	require.Equal(t, 1, node.extensionReads)
}

func TestVaultStubIsNotQuotedWhenTheNodeIgnoresIt(t *testing.T) {
	t.Parallel()
	// The node accepts the request and does not fail: only the stub's own probe tells it apart.
	for name, node := range map[string]*fakeNode{
		"the probe reverts":  {t: t, ignoreOverrides: true},
		"the probe is wrong": {t: t, wrongMagic: true},
	} {
		client := startFakeNode(t, node)
		_, quoted, err := frontierStub().TryBlockAndAggregate(context.Background(), client, client.R(), nil)
		require.NoError(t, err, name)
		require.False(t, quoted, name)
		require.Len(t, node.aggregates, 1, name)
		require.Contains(t, node.aggregates[0].override, shared.Vault(valueobject.ChainIDBase, valueobject.ExchangeFrontierECLP), name)
	}
}

// A node that rejects the override is retried once under the stub, then probed plain: the plain read
// succeeding means the node rejects overrides, so the pool is stored unquotable, not left stale.
func TestVaultStubIsNotQuotedWhenTheNodeRejectsTheOverride(t *testing.T) {
	t.Parallel()
	node := &fakeNode{t: t, rejectOverrides: true}
	client := startFakeNode(t, node)

	_, quoted, err := frontierStub().TryBlockAndAggregate(context.Background(), client, client.R(), nil)
	require.NoError(t, err)
	require.False(t, quoted)
	require.Equal(t, 2, node.rejected) // the stubbed read ran twice
	require.Equal(t, 1, node.plainCalls)
	require.Len(t, node.aggregates, 1) // only the plain probe is answered
	require.Nil(t, node.aggregates[0].override)
	require.Equal(t, 1, node.extensionReads)
}

// A transient failure is retried once under the stub within the same refresh: a healthy pool is
// refreshed, not wiped and not left stale.
func TestVaultStubRetriesATransientRPCFailure(t *testing.T) {
	t.Parallel()
	node := &fakeNode{t: t, failFirstAggregates: 1}
	client := startFakeNode(t, node)

	_, quoted, err := frontierStub().TryBlockAndAggregate(context.Background(), client, client.R(), nil)
	require.NoError(t, err)
	require.True(t, quoted)
	require.Len(t, node.aggregates, 2)
	require.Zero(t, node.plainCalls)
	require.Equal(t, 1, node.extensionReads)
}

// When the stubbed read and the plain probe all fail, the error is returned: pool-service keeps the
// pool's last good state instead of storing static rates or zero reserves.
func TestVaultStubReturnsTheErrorWhenEveryReadFails(t *testing.T) {
	t.Parallel()
	node := &fakeNode{t: t, failAggregates: true}
	client := startFakeNode(t, node)

	_, quoted, err := frontierStub().TryBlockAndAggregate(context.Background(), client, client.R(), nil)
	require.Error(t, err)
	require.False(t, quoted)
	require.Len(t, node.aggregates, 3) // two stubbed reads, one plain
	require.Equal(t, 1, node.plainCalls)
}

// A failed getVaultExtension() aborts the refresh with the error; nothing is cached, so the next
// refresh reads the extension again and succeeds.
func TestVaultStubReturnsTheErrorWhenTheExtensionCannotBeRead(t *testing.T) {
	t.Parallel()
	broken := &fakeNode{t: t, failExtension: true}
	brokenClient := startFakeNode(t, broken)
	stub := frontierStub()

	_, _, err := stub.TryBlockAndAggregate(context.Background(), brokenClient, brokenClient.R(), nil)
	require.Error(t, err)
	require.Empty(t, broken.aggregates)
	require.Equal(t, 1, broken.extensionReads)

	healthy := &fakeNode{t: t}
	healthyClient := startFakeNode(t, healthy)
	_, quoted, err := stub.TryBlockAndAggregate(context.Background(), healthyClient, healthyClient.R(), nil)
	require.NoError(t, err)
	require.True(t, quoted)
	require.Equal(t, 1, healthy.extensionReads) // the failure cached nothing
}

// The caller's own Vault override (balance, stateDiff) must reach the node alongside the stub code.
func TestVaultStubKeepsCallerVaultOverrides(t *testing.T) {
	t.Parallel()
	node := &fakeNode{t: t}
	client := startFakeNode(t, node)
	vault := shared.Vault(valueobject.ChainIDBase, valueobject.ExchangeFrontierECLP)
	overrides := map[common.Address]gethclient.OverrideAccount{
		vault: {
			Balance:   big.NewInt(0x7b),
			StateDiff: map[common.Hash]common.Hash{common.HexToHash("0x7"): common.HexToHash("0x9")},
		},
	}

	_, quoted, err := frontierStub().TryBlockAndAggregate(context.Background(), client, client.R(), overrides)
	require.NoError(t, err)
	require.True(t, quoted)
	require.Len(t, node.aggregates, 1)
	require.Equal(t, compiledVaultStub(t, testVaultExtension), node.aggregates[0].override[vault])
	sent := node.aggregates[0].fields[vault]
	require.Equal(t, "0x7b", sent["balance"])
	require.Equal(t, map[string]any{common.HexToHash("0x7").Hex(): common.HexToHash("0x9").Hex()}, sent["stateDiff"])
}

type (
	refresher interface {
		GetNewPoolState(context.Context, entity.Pool, pool.GetNewPoolStateParams) (entity.Pool, error)
	}
	// batchRefresher is how pool-service refreshes a pool: planned calls, then the result is applied.
	batchRefresher interface {
		LazyNewPoolState(context.Context, entity.Pool, pool.GetNewPoolStateParams) (pool.ILazyRequest, func(*big.Int) (entity.Pool, error), error)
	}
)

func asRefresher[T refresher](newTracker func(*shared.Config, *ethrpc.Client) (T, error)) func(*shared.Config, *ethrpc.Client) (refresher, error) {
	return func(cfg *shared.Config, client *ethrpc.Client) (refresher, error) { return newTracker(cfg, client) }
}

// Every pool type a Frontier exchange lists reads the Vault through the stub, and the same tracker on a
// Balancer v3 exchange sends the request it always did: no override, no extra call.
func TestEveryTrackerReadsTheVaultThroughTheStubForFrontierOnly(t *testing.T) {
	t.Parallel()
	vault := shared.Vault(valueobject.ChainIDBase, valueobject.ExchangeFrontierECLP)
	// frontier-quantamm and frontier-reclamm have no exchange constant; the stub is gated on the
	// exchange prefix, so the trackers are checked with one.
	for _, tc := range []struct {
		name, frontier, origin string
		newTracker             func(*shared.Config, *ethrpc.Client) (refresher, error)
	}{
		{"eclp", valueobject.ExchangeFrontierECLP, valueobject.ExchangeBalancerV3ECLP, asRefresher(eclp.NewPoolTracker)},
		{"eclp lazy", valueobject.ExchangeFrontierECLP, valueobject.ExchangeBalancerV3ECLP, asRefresher(eclplazy.NewPoolTracker)},
		{"stable", valueobject.ExchangeFrontierStable, valueobject.ExchangeBalancerV3Stable, asRefresher(stable.NewPoolTracker)},
		{"stable lazy", valueobject.ExchangeFrontierStable, valueobject.ExchangeBalancerV3Stable, asRefresher(stablelazy.NewPoolTracker)},
		{"weighted", valueobject.ExchangeFrontierWeighted, valueobject.ExchangeBalancerV3Weighted, asRefresher(weighted.NewPoolTracker)},
		{"weighted lazy", valueobject.ExchangeFrontierWeighted, valueobject.ExchangeBalancerV3Weighted, asRefresher(weightedlazy.NewPoolTracker)},
		{"quant-amm", "frontier-quantamm", valueobject.ExchangeBalancerV3QuantAMM, asRefresher(quantamm.NewPoolTracker)},
		{"reclamm", "frontier-reclamm", valueobject.ExchangeBalancerV3ReCLAMM, asRefresher(reclamm.NewPoolTracker)},
	} {
		for _, exchange := range []string{tc.frontier, tc.origin} {
			frontier := exchange == tc.frontier
			node := &fakeNode{t: t, failAggregates: true}
			client := startFakeNode(t, node)
			tracker, err := tc.newTracker(&shared.Config{DexID: exchange, ChainID: valueobject.ChainIDBase, VaultExplorer: vault.Hex()}, client)
			require.NoError(t, err)
			p := entity.Pool{
				Address:     "0x99e1fe606c57c053f60e63e9afcae8a9ce12d319",
				Exchange:    exchange,
				StaticExtra: `{"buffs":["",""]}`, // quant-amm reads its embedded StaticExtra
				Tokens:      []*entity.PoolToken{{Address: "0xa"}, {Address: "0xb"}},
				Reserves:    []string{"0", "0"},
			}
			underStub := testAggregate{override: map[common.Address][]byte{vault: compiledVaultStub(t, testVaultExtension)}}
			probes := func(calls []testCall) []testCall {
				return lo.Filter(calls, func(c testCall, _ int) bool { return bytes.Equal(c.CallData, vaultStubProbeData) })
			}

			_, err = tracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			name := tc.name + " " + exchange
			require.Error(t, err, name) // every read fails, stubbed and plain: the error is returned
			require.Len(t, node.aggregates, lo.Ternary(frontier, 3, 1), name)
			if frontier {
				require.Equal(t, underStub.override, node.aggregates[0].override, name)
				require.Equal(t, underStub.override, node.aggregates[1].override, name)
				require.Nil(t, node.aggregates[2].override, name) // the plain probe carries no stub
			} else {
				require.Nil(t, node.aggregates[0].override, name)
			}
			require.Len(t, probes(node.aggregates[0].calls), lo.Ternary(frontier, 1, 0), name)
			if !frontier {
				require.Zero(t, node.extensionReads, name)
			}

			if batch, ok := tracker.(batchRefresher); ok {
				req, _, err := batch.LazyNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
				require.NoError(t, err, name)
				calls := lo.Map(req.GetCallMsgs(), func(m ethereum.CallMsg, _ int) testCall {
					return testCall{Target: *m.To, CallData: m.Data}
				})
				codes := lo.MapValues(req.(pool.ILazyRequestWithOverrides).GetOverrides(), func(o gethclient.OverrideAccount, _ common.Address) []byte { return o.Code })
				if frontier {
					require.Equal(t, underStub.override, codes, name)
				} else {
					require.Empty(t, codes, name)
				}
				require.Len(t, probes(calls), lo.Ternary(frontier, 1, 0), name)
				for _, probe := range probes(calls) {
					require.Equal(t, vault, probe.Target, name)
				}
			}
		}
	}
}

func asBatchRefresher[T batchRefresher](newTracker func(*shared.Config, *ethrpc.Client) (T, error)) func(*shared.Config, *ethrpc.Client) (batchRefresher, error) {
	return func(cfg *shared.Config, client *ethrpc.Client) (batchRefresher, error) {
		return newTracker(cfg, client)
	}
}

var lazyTrackers = []struct {
	name, frontier, origin string
	newTracker             func(*shared.Config, *ethrpc.Client) (batchRefresher, error)
}{
	{"eclp lazy", valueobject.ExchangeFrontierECLP, valueobject.ExchangeBalancerV3ECLP, asBatchRefresher(eclplazy.NewPoolTracker)},
	{"stable lazy", valueobject.ExchangeFrontierStable, valueobject.ExchangeBalancerV3Stable, asBatchRefresher(stablelazy.NewPoolTracker)},
	{"weighted lazy", valueobject.ExchangeFrontierWeighted, valueobject.ExchangeBalancerV3Weighted, asBatchRefresher(weightedlazy.NewPoolTracker)},
}

// unpackCall feeds one planned call its answer, as a batch consumer would after eth_call returns.
func unpackCall(t *testing.T, req pool.ILazyRequest, selector, answer []byte) {
	t.Helper()
	for i, msg := range req.GetCallMsgs() {
		if bytes.Equal(msg.Data[:4], selector) {
			require.NoError(t, req.GetUnpacks()[i](answer))
			return
		}
	}
	require.FailNow(t, "the request has no call "+hexutil.Encode(selector))
}

// The batch delivered the pool data but the probe magic is absent: the node ignored the override, so
// the pool is stored unquotable at the refresh's block and time, without a non-batch rerun.
func TestBatchedPoolIsNotQuotedWhenTheOverrideWasIgnored(t *testing.T) {
	t.Parallel()
	getPoolData := shared.VaultExplorerABI.Methods[shared.VaultMethodGetPoolData]
	for _, tc := range lazyTrackers {
		node := &fakeNode{t: t}
		client := startFakeNode(t, node)
		tracker, err := tc.newTracker(&shared.Config{
			DexID: tc.frontier, ChainID: valueobject.ChainIDBase, VaultExplorer: "http://vault",
		}, client)
		require.NoError(t, err, tc.name)
		p := entity.Pool{
			Address: "0x99e1fe606c57c053f60e63e9afcae8a9ce12d319", Exchange: tc.frontier,
			StaticExtra: "{}", Tokens: []*entity.PoolToken{{Address: "0xa"}, {Address: "0xb"}},
			Reserves: []string{"1", "2"}, BlockNumber: 100, Timestamp: 1,
		}

		req, applyResult, err := tracker.LazyNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err, tc.name)
		unpackCall(t, req, getPoolData.ID, lo.Must(getPoolData.Outputs.Pack(testPoolData().PoolData)))
		start := time.Now().Unix()
		refreshed, err := applyResult(big.NewInt(101))
		require.NoError(t, err, tc.name)
		require.Equal(t, entity.PoolReserves{"0", "0"}, refreshed.Reserves, tc.name)
		require.Equal(t, uint64(101), refreshed.BlockNumber, tc.name)
		require.GreaterOrEqual(t, refreshed.Timestamp, start, tc.name)
		require.Empty(t, node.aggregates, tc.name) // the data was read: no non-batch rerun
	}
}

// The batch delivered no pool data (a transient batch error or a node rejecting the override leaves
// every call unread): nothing is decided from the probe, the non-batch refresh runs instead and its
// policy applies — a transient failure is retried and the pool refreshed, a node where every read
// fails returns the error so pool-service keeps the last state.
func TestBatchedRefreshRerunsWhenTheBatchDeliveredNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range lazyTrackers {
		for _, tc2 := range []struct {
			name           string
			node           fakeNode
			wantErr        bool
			wantReserves   entity.PoolReserves
			wantAggregates int
		}{
			{"every read fails", fakeNode{failAggregates: true}, true, nil, 3},
			{"transient failure", fakeNode{answerCalls: true, failFirstAggregates: 1}, false, entity.PoolReserves{"1", "2"}, 2},
		} {
			for _, probeAnswered := range []bool{true, false} {
				name := tc.name + " " + tc2.name + " probeAnswered=" + strconv.FormatBool(probeAnswered)
				node := tc2.node
				node.t = t
				node.aggregates = nil
				client := startFakeNode(t, &node)
				tracker, err := tc.newTracker(&shared.Config{
					DexID: tc.frontier, ChainID: valueobject.ChainIDBase, VaultExplorer: "http://vault",
				}, client)
				require.NoError(t, err, name)
				p := entity.Pool{
					Address: "0x99e1fe606c57c053f60e63e9afcae8a9ce12d319", Exchange: tc.frontier,
					StaticExtra: "{}", Tokens: []*entity.PoolToken{{Address: "0xa"}, {Address: "0xb"}},
					Reserves: []string{"1", "2"}, BlockNumber: 100, Timestamp: 1,
				}

				req, applyResult, err := tracker.LazyNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
				require.NoError(t, err, name)
				// The pool data did not come back; the probe either answered or failed with the rest.
				if probeAnswered {
					unpackCall(t, req, vaultStubProbeData, common.RightPadBytes([]byte("KyberSwapVaultStub"), 32))
				}
				refreshed, err := applyResult(big.NewInt(101))
				if tc2.wantErr {
					require.Error(t, err, name)
				} else {
					require.NoError(t, err, name)
					require.Equal(t, tc2.wantReserves, refreshed.Reserves, name)
					require.Equal(t, uint64(1), refreshed.BlockNumber, name) // the non-batch refresh's block
				}
				require.Len(t, node.aggregates, tc2.wantAggregates, name)
			}
		}
	}
}

// A node that persistently rejects the override leaves the pool unquotable, not stale: the trackers
// store zero reserves at the refresh's block and time after the plain probe succeeds.
func TestTrackerStoresUnquotableWhenTheNodeRejectsTheOverride(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, exchange string
		newTracker     func(*shared.Config, *ethrpc.Client) (refresher, error)
	}{
		{"eclp", valueobject.ExchangeFrontierECLP, asRefresher(eclp.NewPoolTracker)},
		{"eclp lazy", valueobject.ExchangeFrontierECLP, asRefresher(eclplazy.NewPoolTracker)},
		{"stable", valueobject.ExchangeFrontierStable, asRefresher(stable.NewPoolTracker)},
		{"stable lazy", valueobject.ExchangeFrontierStable, asRefresher(stablelazy.NewPoolTracker)},
		{"weighted", valueobject.ExchangeFrontierWeighted, asRefresher(weighted.NewPoolTracker)},
		{"weighted lazy", valueobject.ExchangeFrontierWeighted, asRefresher(weightedlazy.NewPoolTracker)},
	} {
		node := &fakeNode{t: t, rejectOverrides: true, answerCalls: true}
		client := startFakeNode(t, node)
		tracker, err := tc.newTracker(&shared.Config{
			DexID: tc.exchange, ChainID: valueobject.ChainIDBase,
			VaultExplorer: shared.Vault(valueobject.ChainIDBase, tc.exchange).Hex(),
		}, client)
		require.NoError(t, err, tc.name)
		p := entity.Pool{
			Address: "0x99e1fe606c57c053f60e63e9afcae8a9ce12d319", Exchange: tc.exchange,
			StaticExtra: "{}", Tokens: []*entity.PoolToken{{Address: "0xa"}, {Address: "0xb"}},
			Reserves: []string{"1", "2"}, Timestamp: 1,
		}

		start := time.Now().Unix()
		refreshed, err := tracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err, tc.name)
		require.Equal(t, entity.PoolReserves{"0", "0"}, refreshed.Reserves, tc.name)
		require.Equal(t, uint64(1), refreshed.BlockNumber, tc.name)
		require.GreaterOrEqual(t, refreshed.Timestamp, start, tc.name)
		require.Equal(t, 2, node.rejected, tc.name)
		require.Equal(t, 1, node.plainCalls, tc.name)
	}
}

// A failed getVaultExtension() aborts a batched Frontier refresh with the error before any call is
// queued; an origin exchange never reads the extension and queues its plain request as always.
func TestBatchedRefreshReturnsTheErrorWhenTheExtensionCannotBeRead(t *testing.T) {
	t.Parallel()
	for _, tc := range lazyTrackers {
		for _, exchange := range []string{tc.frontier, tc.origin} {
			name := tc.name + " " + exchange
			node := &fakeNode{t: t, failExtension: true}
			client := startFakeNode(t, node)
			tracker, err := tc.newTracker(&shared.Config{
				DexID: exchange, ChainID: valueobject.ChainIDBase, VaultExplorer: "http://vault",
			}, client)
			require.NoError(t, err, name)
			p := entity.Pool{
				Address: "0x99e1fe606c57c053f60e63e9afcae8a9ce12d319", Exchange: exchange,
				StaticExtra: "{}", Tokens: []*entity.PoolToken{{Address: "0xa"}, {Address: "0xb"}},
				Reserves: []string{"1", "2"},
			}

			req, _, err := tracker.LazyNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
			if exchange == tc.frontier {
				require.Error(t, err, name)
				require.Nil(t, req, name)
				require.Equal(t, 1, node.extensionReads, name)
			} else {
				require.NoError(t, err, name)
				require.NotEmpty(t, req.GetCallMsgs(), name)
				require.Zero(t, node.extensionReads, name)
			}
			require.Empty(t, node.aggregates, name)
		}
	}
}

var (
	weth = common.HexToAddress("0x4200000000000000000000000000000000000006")
	usdc = common.HexToAddress("0x833589fcd6edb6e08f4c7c32d4f71b54bda02913")

	frontierECLPPool = common.HexToAddress("0x99e1fe606c57c053f60e63e9afcae8a9ce12d319")
)

type chainSwap struct {
	tokenIn, tokenOut   common.Address
	amountIn, amountOut *big.Int // a zero amountOut: the router's swap reverted
}

// chainSwaps is what the Frontier batch router's swapExactIn returned for frontierECLPPool, read
// from a call trace of that call at each block. At 68202842 the provider answers the Vault below
// its static rate and every swap reverts with AssetBoundsExceeded.
var chainSwaps = map[uint64][]chainSwap{
	68197250: {
		{weth, usdc, big.NewInt(134111717902027245), big.NewInt(204428079)},
		{weth, usdc, big.NewInt(1e17), big.NewInt(152431521)},
		{weth, usdc, big.NewInt(1e18), big.NewInt(1524222638)},
	},
	68195932: {
		{usdc, weth, big.NewInt(679638925), big.NewInt(445969008793877764)},
		{usdc, weth, big.NewInt(1e8), big.NewInt(65620133701559157)},
		{usdc, weth, big.NewInt(1e10), new(big.Int)},
	},
	68202842: {
		{weth, usdc, big.NewInt(134111717902027245), new(big.Int)},
		{weth, usdc, big.NewInt(1e17), new(big.Int)},
		{weth, usdc, big.NewInt(1e18), new(big.Int)},
		{usdc, weth, big.NewInt(679638925), new(big.Int)},
		{usdc, weth, big.NewInt(1e8), new(big.Int)},
		{usdc, weth, big.NewInt(1e10), new(big.Int)},
	},
}

// BASE_RPC_URL must point at a Base fork pinned at a block of chainSwaps.
func TestVaultStubMatchesVaultSwapOnFork(t *testing.T) {
	test.SkipCI(t)
	rpcURL := os.Getenv("BASE_RPC_URL")
	if rpcURL == "" {
		t.Skip("BASE_RPC_URL is not set")
	}
	ctx := context.Background()
	client, err := ethclient.DialContext(ctx, rpcURL)
	require.NoError(t, err)
	header, err := client.HeaderByNumber(ctx, nil)
	require.NoError(t, err)
	swaps, ok := chainSwaps[header.Number.Uint64()]
	if !ok {
		t.Skipf("no chain swap is recorded for block %d", header.Number)
	}

	vault := shared.Vault(valueobject.ChainIDBase, valueobject.ExchangeFrontierECLP)
	cfg := &shared.Config{DexID: valueobject.ExchangeFrontierECLP, ChainID: valueobject.ChainIDBase, VaultExplorer: vault.Hex()}
	ethrpcClient := ethrpc.New(rpcURL).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
	lazyTracker, err := eclplazy.NewPoolTracker(cfg, ethrpcClient)
	require.NoError(t, err)
	plainTracker, err := eclp.NewPoolTracker(cfg, ethrpcClient)
	require.NoError(t, err)
	trackers := map[string]func(context.Context, entity.Pool) (entity.Pool, error){
		"eclp": func(ctx context.Context, p entity.Pool) (entity.Pool, error) {
			return plainTracker.GetNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
		},
		"eclp lazy": func(ctx context.Context, p entity.Pool) (entity.Pool, error) {
			return lazyTracker.GetNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
		},
		// The batch path runs each call on its own with the Vault code override, as pool-service does.
		"eclp lazy batch": func(ctx context.Context, p entity.Pool) (entity.Pool, error) {
			req, applyResult, err := lazyTracker.LazyNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
			if err != nil {
				return entity.Pool{}, err
			}
			msgs, unpacks := req.GetCallMsgs(), req.GetUnpacks()
			calls := make([]eth.BatchCall, len(msgs))
			overrides := req.(pool.ILazyRequestWithOverrides).GetOverrides()
			for i, msg := range msgs {
				calls[i] = eth.BatchCall{To: hexutil.Encode(msg.To.Bytes()), Data: msg.Data, From: msg.From, Overrides: overrides}
			}
			results, callErrs, err := eth.BatchEthCall(ctx, client.Client(), calls, nil)
			if err != nil {
				return entity.Pool{}, err
			}
			for i := range results {
				if callErrs[i] != nil {
					return entity.Pool{}, callErrs[i]
				}
				if err := unpacks[i](results[i]); err != nil {
					return entity.Pool{}, err
				}
			}
			return applyResult(nil)
		},
	}

	t.Logf("block %d", header.Number)
	for name, track := range trackers {
		p, err := track(ctx, entity.Pool{
			Address:     frontierECLPPool.Hex(),
			Exchange:    valueobject.ExchangeFrontierECLP,
			StaticExtra: "{}",
			Tokens:      []*entity.PoolToken{{Address: hexutil.Encode(weth[:])}, {Address: hexutil.Encode(usdc[:])}},
			Reserves:    []string{"0", "0"},
		})
		require.NoError(t, err, name)
		require.NotEqual(t, []string{"0", "0"}, p.Reserves, name)
		t.Logf("%s reserves %v extra %s", name, p.Reserves, p.Extra)
		sim, err := eclp.NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err, name)

		for _, s := range swaps {
			out, err := sim.CalcAmountOut(pool.CalcAmountOutParams{TokenOut: hexutil.Encode(s.tokenOut[:]),
				TokenAmountIn: pool.TokenAmount{Token: hexutil.Encode(s.tokenIn[:]), Amount: s.amountIn}})
			if s.amountOut.Sign() == 0 {
				require.Error(t, err, name)
				t.Logf("%s %s -> %s %s: reverts on chain and in dex-lib (%v)", name, s.tokenIn, s.tokenOut, s.amountIn, err)
				continue
			}
			require.NoError(t, err, name)
			t.Logf("%s %s -> %s %s: dex-lib %s, chain %s", name, s.tokenIn, s.tokenOut, s.amountIn,
				out.TokenAmountOut.Amount, s.amountOut)
			require.Equal(t, s.amountOut, out.TokenAmountOut.Amount, name)
		}
	}
}
