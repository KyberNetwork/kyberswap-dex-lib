package unipool

import (
	"bytes"
	"context"
	"math/big"
	"os"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
	utilabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Live checks of the tracker and of the liquidation replay against the deployed pairs. They need an archive
// RPC per chain (ARBITRUM_RPC_URL, BASE_RPC_URL, BSC_RPC_URL, ETHEREUM_RPC_URL) and are skipped on CI.

const multicall3 = "0xcA11bde05977b3631167028862bE2a173976CA11"

var liveChains = []struct{ env, factory string }{
	{"ARBITRUM_RPC_URL", "0xa88216E6Cf409a25c719234C4817628Ae406b6A7"},
	{"BASE_RPC_URL", "0xC264944E9E7073F8F98fEf7338Cda973914FcA44"},
	{"BSC_RPC_URL", "0xabD8DC06559634e59F6698c33A5E65e90e917b91"},
	{"ETHEREUM_RPC_URL", "0xaCb586186f72D7bB7fA68ffe53e88bbcdcCD60e4"},
}

// The pair getters used only to check the replay: getReservesAndFees (what the Kyber executor prices on),
// previewInterestMultiplier0/1 and previewYieldAccumulator.
const liveCheckABIJSON = `[
{"type":"function","name":"getReservesAndFees","inputs":[],"outputs":[{"name":"reserve0_","type":"uint128"},
 {"name":"reserve1_","type":"uint128"},{"name":"virtualReserves_","type":"tuple","components":[
 {"name":"virtualReserve0In","type":"uint128"},{"name":"virtualReserve0Out","type":"uint128"},
 {"name":"virtualReserve1In","type":"uint128"},{"name":"virtualReserve1Out","type":"uint128"}]},
 {"name":"feeLpBps_","type":"uint16"},{"name":"feePoolBps_","type":"uint16"}],"stateMutability":"view"},
{"type":"function","name":"previewInterestMultiplier0","inputs":[{"name":"timestamp","type":"uint256"}],
 "outputs":[{"name":"","type":"uint256"}],"stateMutability":"view"},
{"type":"function","name":"previewInterestMultiplier1","inputs":[{"name":"timestamp","type":"uint256"}],
 "outputs":[{"name":"","type":"uint256"}],"stateMutability":"view"},
{"type":"function","name":"previewYieldAccumulator","inputs":[{"name":"isToken0","type":"bool"}],
 "outputs":[{"name":"","type":"uint256"}],"stateMutability":"view"},
{"type":"function","name":"calcTickHash","inputs":[{"name":"tickNumber","type":"int16"},
 {"name":"tickVersion","type":"uint232"},{"name":"asset","type":"address"},{"name":"pair","type":"address"}],
 "outputs":[{"name":"","type":"bytes32"}],"stateMutability":"pure"}]`

type reservesAndFeesABI struct {
	Reserve0        *big.Int
	Reserve1        *big.Int
	VirtualReserves virtualReservesABI
	FeeLpBps        uint16
	FeePoolBps      uint16
}

func liveClient(t *testing.T, env string) *ethrpc.Client {
	t.Helper()
	url := os.Getenv(env)
	if url == "" {
		t.Skipf("%s not set", env)
	}
	return ethrpc.New(url).SetMulticallContract(common.HexToAddress(multicall3))
}

func liveCheckABI(t *testing.T) abi.ABI {
	t.Helper()
	parsed, err := abi.JSON(bytes.NewReader([]byte(liveCheckABIJSON)))
	require.NoError(t, err)
	return parsed
}

// TestTrackerLive_ReplaysTheExecutorPreview tracks every pair of each chain at the latest block B, then checks the
// simulator at block B's timestamp against the pair at B: the interest multipliers and yield accumulators of
// updateState, and the reserves and virtual reserves of getReservesAndFees (updateState plus one liquidation
// pass, which the Kyber executor prices on).
func TestTrackerLive_ReplaysTheExecutorPreview(t *testing.T) {
	test.SkipCI(t)
	checkABI := liveCheckABI(t)
	for _, chain := range liveChains {
		t.Run(chain.env, func(t *testing.T) {
			client := liveClient(t, chain.env)
			cfg := &Config{DexID: DexType, FactoryAddress: chain.factory, NewPoolLimit: 100}
			lister, err := NewPoolsListUpdater(cfg, client)
			require.NoError(t, err)
			pools, _, err := lister.GetNewPools(context.Background(), nil)
			require.NoError(t, err)
			tracker, err := NewPoolTracker(cfg, client)
			require.NoError(t, err)
			for _, p := range pools {
				p, err := tracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
				require.NoError(t, err, p.Address)
				sim, err := NewPoolSimulator(p)
				require.NoError(t, err, p.Address)

				block := new(big.Int).SetUint64(p.BlockNumber)
				header, err := client.GetETHClient().HeaderByNumber(context.Background(), block)
				require.NoError(t, err)
				now := header.Time

				var rf reservesAndFeesABI
				var m0, m1, y0, y1 *big.Int
				ts := new(big.Int).SetUint64(now)
				req := client.NewRequest().SetContext(context.Background()).SetBlockNumber(block)
				for _, c := range []struct {
					method string
					params []any
					out    any
				}{
					{"getReservesAndFees", nil, &rf},
					{"previewInterestMultiplier0", []any{ts}, &m0},
					{"previewInterestMultiplier1", []any{ts}, &m1},
					{"previewYieldAccumulator", []any{true}, &y0},
					{"previewYieldAccumulator", []any{false}, &y1},
				} {
					req.AddCall(&ethrpc.Call{ABI: checkABI, Target: p.Address, Method: c.method, Params: c.params},
						[]any{c.out})
				}
				_, err = req.Aggregate()
				require.NoError(t, err, p.Address)

				var exec pairState
				preview, err := sim.liquidations(&exec, now)
				require.NoError(t, err, p.Address)
				require.Equal(t, m0.String(), preview.multiplier[0].Dec(), "%s multiplier 0", p.Address)
				require.Equal(t, m1.String(), preview.multiplier[1].Dec(), "%s multiplier 1", p.Address)
				require.Equal(t, y0.String(), preview.yieldAcc[0].Dec(), "%s yield accumulator 0", p.Address)
				require.Equal(t, y1.String(), preview.yieldAcc[1].Dec(), "%s yield accumulator 1", p.Address)
				want := []string{rf.Reserve0.String(), rf.Reserve1.String(),
					rf.VirtualReserves.VirtualReserve0In.String(), rf.VirtualReserves.VirtualReserve0Out.String(),
					rf.VirtualReserves.VirtualReserve1In.String(), rf.VirtualReserves.VirtualReserve1Out.String()}
				got := []string{preview.reserve[0].Dec(), preview.reserve[1].Dec(), preview.vr[vr0In].Dec(),
					preview.vr[vr0Out].Dec(), preview.vr[vr1In].Dec(), preview.vr[vr1Out].Dec()}
				require.Equal(t, want, got, "%s getReservesAndFees at block %d", p.Address, p.BlockNumber)
				t.Logf("%s block %d populated ticks %d/%d, pending %d", p.Address, p.BlockNumber,
					len(sim.side[0].Ticks), len(sim.side[1].Ticks), exec.liquidatedTicks)
			}
		})
	}
}

// TestTrackerLive_RecordFixtures writes the testdata fixtures of the deployed pairs: the tracker's state at a
// past block. Run with UNIPOOL_RECORD=1.
func TestTrackerLive_RecordFixtures(t *testing.T) {
	test.SkipCI(t)
	if os.Getenv("UNIPOOL_RECORD") == "" {
		t.Skip("UNIPOOL_RECORD not set")
	}
	for _, f := range []struct {
		env, factory, pair, file string
		block                    uint64
	}{
		// the block before Kyber tx 0xefa8c0df…: its swap liquidated EV/USD₮0 tick 3677
		{"ARBITRUM_RPC_URL", liveChains[0].factory, uniPoolArbEVUSDTPair, kyberTxFixture, 527135457},
		// the block before a swap that liquidated BTCB/USDT tick -1086, which held every vault share of USDT
		{"BSC_RPC_URL", liveChains[2].factory, bscUSDTBTCBPair, bscWithdrawAllFixture, 134719108},
	} {
		client := liveClient(t, f.env)
		cfg := &Config{DexID: DexType, FactoryAddress: f.factory, NewPoolLimit: 1}
		lister, err := NewPoolsListUpdater(cfg, client)
		require.NoError(t, err)
		pools, err := lister.initPools(context.Background(), []common.Address{common.HexToAddress(f.pair)})
		require.NoError(t, err)
		p := pools[0]
		tracker, err := NewPoolTracker(cfg, client)
		require.NoError(t, err)
		block := new(big.Int).SetUint64(f.block)
		static, err := tracker.staticExtra(context.Background(), p, block)
		require.NoError(t, err)
		state, err := tracker.fetchState(context.Background(), p, static, block)
		require.NoError(t, err)
		require.NoError(t, writePoolState(&p, state, static))
		p.BlockNumber, p.Timestamp = f.block, 0
		b, err := json.MarshalIndent(p, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(f.file, append(b, '\n'), 0o600))
	}
}

// TestTrackerLive_RecordRPC writes testdata/arbitrum_weth_usdt0_rpc.json: what the arbitrum node answers to the
// refresh of the WETH/USD₮0 pair found from its PairCreated log, through Multicall3. Run with UNIPOOL_RECORD=1.
func TestTrackerLive_RecordRPC(t *testing.T) {
	if os.Getenv("UNIPOOL_RECORD") == "" {
		t.Skip("UNIPOOL_RECORD not set")
	}
	url := testutil.LiveURL(t, "ARBITRUM_RPC_URL")
	recorder := &rpcRecorder{rec: &rpcRecording{Calls: map[string]string{}, Storage: map[string]string{}}}
	live := testutil.DialLiveVia(t, url, recorder)
	tracker, err := NewPoolTracker(&Config{DexID: DexType, FactoryAddress: uniPoolArbFactoryAddr}, live.Ethrpc)
	require.NoError(t, err)
	p, err := tracker.GetNewPoolState(context.Background(), *pairCreatedWethUsdt0(t), pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.NoError(t, recorder.err)

	rec := recorder.rec
	rec.Head = p.BlockNumber
	head := new(big.Int).SetUint64(rec.Head)
	plain := testutil.DialLive(t, url)
	header, err := plain.Eth.HeaderByNumber(context.Background(), head)
	require.NoError(t, err)
	rec.Timestamp = header.Time
	var multicallBlock *big.Int
	_, err = plain.Ethrpc.NewRequest().SetBlockNumber(head).AddCall(&ethrpc.Call{ABI: utilabi.Multicall3ABI,
		Target: testutil.Multicall3.Hex(), Method: "getBlockNumber"}, []any{&multicallBlock}).Call()
	require.NoError(t, err)
	rec.MulticallBlock = multicallBlock.Uint64()

	b, err := json.MarshalIndent(rec, "", " ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(wethUsdt0RPCFixture, append(b, '\n'), 0o600))
	t.Logf("head %d (multicall block %d): %d calls, %d storage reads", rec.Head, rec.MulticallBlock,
		len(rec.Calls), len(rec.Storage))
}

// tickHash must be the vault's calcTickHash, which keys the tick shares the tracker reads.
func TestTrackerLive_TickHash(t *testing.T) {
	test.SkipCI(t)
	client := liveClient(t, "ARBITRUM_RPC_URL")
	checkABI := liveCheckABI(t)
	asset, pair := common.HexToAddress(arbUSDTAddr), common.HexToAddress(uniPoolArbEVUSDTPair)
	for _, tc := range []struct {
		tick    int16
		version int64
	}{{-5785, 0}, {-3604, 1}, {-1, 7}, {0, 0}, {3677, 0}, {11515, 1 << 40}} {
		var want [32]byte
		_, err := client.NewRequest().AddCall(&ethrpc.Call{ABI: checkABI, Target: arbVault, Method: "calcTickHash",
			Params: []any{tc.tick, big.NewInt(tc.version), asset, pair}}, []any{&want}).Call()
		require.NoError(t, err)
		require.Equal(t, common.Hash(want), tickHash(tc.tick, uint256.NewInt(uint64(tc.version)), asset, pair), "tick %d", tc.tick)
	}
}
