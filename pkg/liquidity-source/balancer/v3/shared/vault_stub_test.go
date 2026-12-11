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
	"strings"
	"testing"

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
// the Vault stub's probe, and every other inner call reverts. rejectOverrides fails every eth_call
// that carries a state override; ignoreOverrides and wrongMagic answer the probe as a node that did
// not run the stub would. The probe is answered only when the request carried the Vault's code override.
type fakeNode struct {
	t               *testing.T
	rejectOverrides bool
	ignoreOverrides bool
	wrongMagic      bool
	failAggregates  bool // record the request, then answer with an error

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
		if n.failAggregates {
			writeRPCError(n.t, w, single["id"], "boom")
			return
		}
		results := lo.Map(aggregate.calls, func(c testCall, _ int) testResult {
			if !bytes.Equal(c.CallData, vaultStubProbeData) || aggregate.override == nil || n.ignoreOverrides {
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

func TestVaultStubRetriesWithoutOverrideWhenNodeRejectsIt(t *testing.T) {
	t.Parallel()
	node := &fakeNode{t: t, rejectOverrides: true}
	client := startFakeNode(t, node)

	_, quoted, err := frontierStub().TryBlockAndAggregate(context.Background(), client, client.R(), nil)
	require.NoError(t, err)
	require.False(t, quoted)
	require.Equal(t, 1, node.rejected)
	require.Len(t, node.aggregates, 1) // the retry went out plain
	require.Nil(t, node.aggregates[0].override)
	require.Equal(t, 1, node.extensionReads)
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

			_, _ = tracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{}) // fails: the node answers an error
			name := tc.name + " " + exchange
			require.NotEmpty(t, node.aggregates, name)
			for _, a := range node.aggregates[1:] { // a failed refresh is retried without the override
				require.Nil(t, a.override, name)
			}
			if frontier {
				require.Equal(t, underStub.override, node.aggregates[0].override, name)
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

// A batch consumer that could not run the override leaves the pool data unread: the pool is then
// returned unquotable instead of with static rates.
func TestBatchedPoolIsNotQuotedWhenItsDataWasNotRead(t *testing.T) {
	t.Parallel()
	node := &fakeNode{t: t}
	client := startFakeNode(t, node)
	tracker, err := eclplazy.NewPoolTracker(&shared.Config{
		DexID: valueobject.ExchangeFrontierECLP, ChainID: valueobject.ChainIDBase, VaultExplorer: "http://vault",
	}, client)
	require.NoError(t, err)
	p := entity.Pool{
		Address: "0x99e1fe606c57c053f60e63e9afcae8a9ce12d319", Exchange: valueobject.ExchangeFrontierECLP,
		StaticExtra: "{}", Tokens: []*entity.PoolToken{{Address: "0xa"}, {Address: "0xb"}},
		Reserves: []string{"1", "2"},
	}

	_, applyResult, err := tracker.LazyNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	refreshed, err := applyResult(nil)
	require.NoError(t, err)
	require.Equal(t, entity.PoolReserves{"0", "0"}, refreshed.Reserves)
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
