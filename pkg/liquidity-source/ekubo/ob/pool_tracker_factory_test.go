package ekuboob

import (
	"bytes"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/kutils/klog"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// klog creates its default logger on first use without a lock, which parallel tests would race on.
func TestMain(m *testing.M) {
	klog.Log()
	os.Exit(m.Run())
}

func validMainnetConfig() Config {
	return Config{
		DexID:       DexType,
		ChainID:     valueobject.ChainIDEthereum,
		Core:        mainnetCoreAddr,
		LimitOrders: mainnetLimitOrdersAddr,
		DataFetcher: mainnetDataFetcherAddr,
		Router:      mainnetRouterAddr,
	}
}

func TestConfigValidation(t *testing.T) {
	t.Parallel()

	cfg := validMainnetConfig()
	require.NoError(t, cfg.validate())

	// MegaETH (4326) is not in the supported list.
	megaCfg := validMainnetConfig()
	megaCfg.ChainID = valueobject.ChainIDMegaETH
	require.ErrorIs(t, megaCfg.validate(), ErrUnsupportedChain)

	// Missing address.
	missingCfg := validMainnetConfig()
	missingCfg.DataFetcher = ""
	require.ErrorIs(t, missingCfg.validate(), ErrInvalidConfig)

	missingRouterCfg := validMainnetConfig()
	missingRouterCfg.Router = ""
	require.ErrorIs(t, missingRouterCfg.validate(), ErrInvalidConfig)

	// Duplicate contract addresses.
	dupCfg := validMainnetConfig()
	dupCfg.DataFetcher = dupCfg.LimitOrders
	require.ErrorIs(t, dupCfg.validate(), ErrInvalidConfig)

	// Identical pair tokens.
	badPairCfg := validMainnetConfig()
	badPairCfg.Pairs = []PairConfig{{TokenA: mainnetUSDCAddr, TokenB: mainnetUSDCAddr}}
	require.ErrorIs(t, badPairCfg.validate(), ErrInvalidConfig)
}

func TestPoolFactoryAndBackfiller_DiscoversMainnetBookAndRoutesLogs(t *testing.T) {
	t.Parallel()

	cfg := validMainnetConfig()
	factory, err := NewPoolFactory(poolfactory.PoolsDecoderParams[Config]{Cfg: &cfg})
	require.NoError(t, err)
	require.True(t, factory.IsEventSupported(common.Hash{}))
	require.False(t, factory.IsEventSupported(common.HexToHash("0x1234")))

	loAddr := common.HexToAddress(mainnetLimitOrdersAddr)
	logs := []types.Log{
		{
			Address:     loAddr,
			Topics:      []common.Hash{},
			Data:        hexutil.MustDecode(mainnetPlaceLogHex),
			BlockNumber: 26_673_776,
			TxHash:      common.HexToHash("0x6a10b588df5f1e83d23315077305b651562558e568c8d5ce5f66373dddadcdf3"),
			Index:       0x119,
		},
		{
			Address:     loAddr,
			Topics:      []common.Hash{},
			Data:        hexutil.MustDecode(mainnetPartialFillLogHex),
			BlockNumber: 26_674_533,
			TxHash:      common.HexToHash("0x80684180f00884fac86de93387bd8db00650bb3bbb63dc6622801146a1519b3d"),
			Index:       0x11,
		},
		{
			Address:     loAddr,
			Topics:      []common.Hash{},
			Data:        hexutil.MustDecode(mainnetWithdrawLogHex),
			BlockNumber: 26_674_817,
			TxHash:      common.HexToHash("0xd62e749d41697b69d57cdbd6bf020dd86d8aad28a900174f18735d74efbb353c"),
			Index:       0xb18,
		},
	}

	// Serve eth_blockNumber and eth_getLogs for FilterLogsBackfiller.
	rpcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "eth_blockNumber":
			reply["result"] = hexutil.EncodeUint64(26_675_000)
		case "eth_getLogs":
			reply["result"] = logs
		default:
			t.Fatalf("unexpected RPC method %s", req.Method)
		}
		require.NoError(t, json.NewEncoder(w).Encode(reply))
	}))
	t.Cleanup(rpcSrv.Close)

	backfiller, err := poolfactory.NewFilterLogsBackfiller(
		factory,
		ethrpc.New(rpcSrv.URL),
		poolfactory.BackfillConfig{
			FactoryAddresses:     []common.Address{loAddr},
			StartBlock:           26_666_613,
			MaxBlockRangePerScan: 10_000,
			Exchange:             DexType,
		},
	)
	require.NoError(t, err)

	discovered, meta, done, err := backfiller.Backfill(t.Context(), nil)
	require.NoError(t, err)
	require.True(t, done)
	require.NotEmpty(t, meta)
	// Only the placement SetBatch creates a pool; Take and pure-cancel SetBatch return nil.
	require.Len(t, discovered, 1)

	wantAddr := BookPoolAddress(loAddr, common.Address{}, common.HexToAddress(mainnetUSDCAddr))
	p := discovered[0]
	require.Equal(t, wantAddr, p.Address)
	require.Equal(t, DexType, p.Type)
	require.Equal(t, entity.PoolReserves{"0", "0"}, p.Reserves)
	require.Len(t, p.Tokens, 2)
	require.Equal(t, mainnetWETHAddr, p.Tokens[0].Address)
	require.Equal(t, mainnetUSDCAddr, p.Tokens[1].Address)

	// Decode routes all 3 logs (placement, take, withdrawal) to the same ETH/USDC book pool address.
	grouped, err := factory.Decode(t.Context(), logs)
	require.NoError(t, err)
	require.Len(t, grouped[wantAddr], 3)
}

func TestPoolsListUpdater_IncrementalSeededPairs(t *testing.T) {
	t.Parallel()

	cfg := validMainnetConfig()
	cfg.Pairs = []PairConfig{
		{TokenA: mainnetUSDCAddr, TokenB: valueobject.NativeAddress},
	}
	lister, err := NewPoolsListUpdater(poollist.PoolsListerParams[Config]{Cfg: &cfg})
	require.NoError(t, err)

	pools1, meta1, err := lister.GetNewPools(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, pools1, 1)
	require.Equal(t, mainnetWETHAddr, pools1[0].Tokens[0].Address)
	require.Equal(t, mainnetUSDCAddr, pools1[0].Tokens[1].Address)

	// Second call with same config emits nothing new.
	pools2, meta2, err := lister.GetNewPools(t.Context(), meta1)
	require.NoError(t, err)
	require.Empty(t, pools2)
	require.Equal(t, meta1, meta2)

	// Adding a second pair (ERC-20 WETH/USDC, distinct from native ETH/USDC) emits only the new pair.
	cfg2 := validMainnetConfig()
	cfg2.Pairs = []PairConfig{
		{TokenA: mainnetUSDCAddr, TokenB: valueobject.NativeAddress},
		{TokenA: mainnetWETHAddr, TokenB: mainnetUSDCAddr},
	}
	lister2, err := NewPoolsListUpdater(poollist.PoolsListerParams[Config]{Cfg: &cfg2})
	require.NoError(t, err)
	pools3, _, err := lister2.GetNewPools(t.Context(), meta2)
	require.NoError(t, err)
	require.Len(t, pools3, 1)
	require.NotEqual(t, pools1[0].Address, pools3[0].Address)
	require.Equal(t, mainnetUSDCAddr, pools3[0].Tokens[0].Address)
	require.Equal(t, mainnetWETHAddr, pools3[0].Tokens[1].Address)
}

func TestPoolTracker_PinnedSnapshotLogsReorgAndTruncation(t *testing.T) {
	t.Parallel()

	loAddr := common.HexToAddress(mainnetLimitOrdersAddr)
	lensAddr := common.HexToAddress(mainnetDataFetcherAddr)
	eth := common.Address{}
	usdc := common.HexToAddress(mainnetUSDCAddr)

	limitOrdersSel := dataFetcherABI.Methods[methodLimitOrders].ID
	depthSel := dataFetcherABI.Methods[methodGetDepthInRange].ID

	var rpcCalls atomic.Int32
	stub := testutil.NewMulticallStub(t, func(target common.Address, callData []byte) (bool, []byte) {
		if target != lensAddr || len(callData) < 4 {
			return false, nil
		}
		switch {
		case bytes.Equal(callData[:4], limitOrdersSel):
			out, err := dataFetcherABI.Methods[methodLimitOrders].Outputs.Pack(loAddr)
			require.NoError(t, err)
			return true, out

		case bytes.Equal(callData[:4], depthSel):
			rpcCalls.Add(1)
			args, err := dataFetcherABI.Methods[methodGetDepthInRange].Inputs.Unpack(callData[4:])
			require.NoError(t, err)
			isToken1 := args[2].(bool)
			startLevel := int32(args[3].(*big.Int).Int64())
			limitLevel := int32(args[4].(*big.Int).Int64())

			var rows []levelDepthRPC
			// Return the mainnet ETH/USDC ask at level -204355 (split across head remaining + queued to test cohort summing)
			// when queried in the middle ask window [-295742, 295742].
			if !isToken1 && startLevel <= -204_355 && -204_355 <= limitLevel {
				rows = append(rows, levelDepthRPC{
					Level:     big.NewInt(-204_355),
					Remaining: big.NewInt(1_000_000_000_000_000),
					Queued:    big.NewInt(500_000_000_000_000),
				})
			}
			out, err := dataFetcherABI.Methods[methodGetDepthInRange].Outputs.Pack(rows)
			require.NoError(t, err)
			return true, out
		}
		return false, nil
	}).At(26_674_532, 1_797_805_000)

	cfg := validMainnetConfig()
	tracker, err := NewPoolTracker(&cfg, stub.Client())
	require.NoError(t, err)

	seedPool, err := buildBookEntityPool(&cfg, loAddr, eth, usdc, 1_797_805_000)
	require.NoError(t, err)

	// 1. Initial refresh reads 6 pinned windows at block 26,674,532 and sums remaining + queued = 1.5e15 wei.
	tracked, err := tracker.GetNewPoolState(t.Context(), *seedPool, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.Equal(t, uint64(26_674_532), tracked.BlockNumber)
	require.Equal(t, "1500000000000000", tracked.Reserves[0])
	require.Equal(t, "0", tracked.Reserves[1])
	require.Equal(t, int32(6), rpcCalls.Load())

	// A scheduled refresh arrives as an empty log. It must read the book again and renew its timestamp.
	rpcCalls.Store(0)
	aged := tracked
	aged.Timestamp -= 50
	refreshed, err := tracker.GetNewPoolState(t.Context(), aged, pool.GetNewPoolStateParams{Logs: []types.Log{{}}})
	require.NoError(t, err)
	require.Equal(t, int32(6), rpcCalls.Load())
	require.Greater(t, refreshed.Timestamp, aged.Timestamp)
	require.Equal(t, tracked.Extra, refreshed.Extra)

	// 2. Incremental Take log at block 26,674,533 updates state without any RPC call, and ignores duplicate <=26674532 logs.
	rpcCalls.Store(0)
	afterFill, err := tracker.GetNewPoolState(t.Context(), tracked, pool.GetNewPoolStateParams{
		Logs: []types.Log{
			{
				Address:     loAddr,
				Topics:      []common.Hash{},
				Data:        hexutil.MustDecode(mainnetPlaceLogHex),
				BlockNumber: 26_673_776, // <= 26674532, must be skipped (not double-counted!)
			},
			{
				Address:     loAddr,
				Topics:      []common.Hash{},
				Data:        hexutil.MustDecode(mainnetPartialFillLogHex),
				BlockNumber: 26_674_533,
				Index:       0x11,
			},
		},
	})
	require.NoError(t, err)
	require.Zero(t, rpcCalls.Load(), "incremental log application must not make RPC calls")
	require.Equal(t, uint64(26_674_533), afterFill.BlockNumber)
	require.Equal(t, "346534910324616", afterFill.Reserves[0])

	// 3. Incremental withdrawal SetBatch log at block 26,674,817 drains the remaining depth to 0 without RPC.
	afterWithdraw, err := tracker.GetNewPoolState(t.Context(), afterFill, pool.GetNewPoolStateParams{
		Logs: []types.Log{
			{
				Address:     loAddr,
				Topics:      []common.Hash{},
				Data:        hexutil.MustDecode(mainnetWithdrawLogHex),
				BlockNumber: 26_674_817,
				Index:       0xb18,
			},
		},
	})
	require.NoError(t, err)
	require.Zero(t, rpcCalls.Load())
	require.Equal(t, uint64(26_674_817), afterWithdraw.BlockNumber)
	require.Equal(t, "0", afterWithdraw.Reserves[0])

	// 4. Removed (reorged) log falls back to a fresh pinned RPC snapshot.
	stub.At(26_674_532, 1_797_805_000)
	reorgRecovered, err := tracker.GetNewPoolState(t.Context(), afterWithdraw, pool.GetNewPoolStateParams{
		Logs: []types.Log{
			{
				Address:     loAddr,
				Topics:      []common.Hash{},
				Data:        hexutil.MustDecode(mainnetWithdrawLogHex),
				BlockNumber: 26_674_817,
				Removed:     true,
			},
		},
	})
	require.NoError(t, err)
	require.Equal(t, int32(6), rpcCalls.Load())
	require.Equal(t, uint64(26_674_532), reorgRecovered.BlockNumber)
	require.Equal(t, "1500000000000000", reorgRecovered.Reserves[0])

	// 5. A reset requires a replacement snapshot at least as recent as the last reset request.
	resetPool, ok := tracker.ResetPoolState(reorgRecovered, 26_674_532)
	require.True(t, ok)
	require.JSONEq(t, `{"resetDue":26674532}`, resetPool.Extra)
	require.Zero(t, resetPool.BlockNumber)

	resetPool, ok = tracker.ResetPoolState(resetPool, 26_674_531)
	require.True(t, ok)
	stub.At(26_674_531, 1_797_804_988)
	_, err = tracker.GetNewPoolState(t.Context(), resetPool, pool.GetNewPoolStateParams{})
	require.ErrorIs(t, err, ErrUnpinnedBlock)
	stub.At(26_674_532, 1_797_805_000)
	restored, err := tracker.GetNewPoolState(t.Context(), resetPool, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.Equal(t, tracked.Extra, restored.Extra)

	// A mismatching log forces a full refresh, which cannot silently miss that log.
	badLog := types.Log{Address: loAddr, Data: []byte{1}, BlockNumber: 26_674_533}
	_, err = tracker.GetNewPoolState(t.Context(), tracked, pool.GetNewPoolStateParams{Logs: []types.Log{badLog}})
	require.ErrorIs(t, err, ErrUnpinnedBlock)

	// 6. Truncation check: MaxLevelsPerSide=1 marks AsksTruncated=true when >1 ask levels exist.
	truncStub := testutil.NewMulticallStub(t, func(_ common.Address, callData []byte) (bool, []byte) {
		if bytes.Equal(callData[:4], limitOrdersSel) {
			out, err := dataFetcherABI.Methods[methodLimitOrders].Outputs.Pack(loAddr)
			require.NoError(t, err)
			return true, out
		}
		args, err := dataFetcherABI.Methods[methodGetDepthInRange].Inputs.Unpack(callData[4:])
		require.NoError(t, err)
		isToken1 := args[2].(bool)
		var rows []levelDepthRPC
		if !isToken1 {
			rows = []levelDepthRPC{
				{Level: big.NewInt(-205_000), Remaining: big.NewInt(100), Queued: big.NewInt(0)},
				{Level: big.NewInt(-204_000), Remaining: big.NewInt(200), Queued: big.NewInt(0)},
			}
		}
		out, err := dataFetcherABI.Methods[methodGetDepthInRange].Outputs.Pack(rows)
		require.NoError(t, err)
		return true, out
	}).At(26_674_600, 1_797_806_000)

	truncCfg := validMainnetConfig()
	truncCfg.MaxLevelsPerSide = 1
	truncTracker, err := NewPoolTracker(&truncCfg, truncStub.Client())
	require.NoError(t, err)
	truncState, err := truncTracker.GetNewPoolState(t.Context(), *seedPool, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	var truncExtra Extra
	require.NoError(t, json.Unmarshal([]byte(truncState.Extra), &truncExtra))
	require.True(t, truncExtra.AsksTruncated)
	require.False(t, truncExtra.BidsTruncated)
	require.Len(t, truncExtra.Asks, 1)
	require.Equal(t, "100", truncState.Reserves[0])
}

func TestTrackerAdvancesOnlyOnMatchingNewLogs(t *testing.T) {
	t.Parallel()
	cfg := validMainnetConfig()
	cfg.MaxLevelsPerSide = 1
	lo := common.HexToAddress(cfg.LimitOrders)
	usdc := common.HexToAddress(mainnetUSDCAddr)
	tr, err := NewPoolTracker(&cfg, nil)
	require.NoError(t, err)
	seed, err := buildBookEntityPool(&cfg, lo, common.Address{}, usdc, 123)
	require.NoError(t, err)
	seed.Extra = `{"tracked":true}`
	seed.BlockNumber = 100
	require.Zero(t, tr.NextUpdateAt(*seed))

	place := types.Log{Address: lo, Data: hexutil.MustDecode(mainnetPlaceLogHex), BlockNumber: 101, Index: 3}
	other := place
	other.Data = bytes.Clone(place.Data)
	other.Data[59] ^= 1 // a different token1 on the same singleton
	other.BlockNumber = 110
	got, err := tr.GetNewPoolState(t.Context(), *seed, pool.GetNewPoolStateParams{Logs: []types.Log{other, place, place}})
	require.NoError(t, err)
	require.Equal(t, uint64(101), got.BlockNumber)
	require.Equal(t, "1500000000000000", got.Reserves[0])
	require.Greater(t, tr.NextUpdateAt(got), got.Timestamp)
	got.Timestamp = 123
	unchanged, err := tr.GetNewPoolState(t.Context(), got, pool.GetNewPoolStateParams{Logs: []types.Log{place, other}})
	require.NoError(t, err)
	require.Equal(t, got, unchanged)

	better := place
	better.BlockNumber = 102
	better.Data = bytes.Clone(place.Data)
	encodeInt24(better.Data[107:110], -204356)
	capped, err := tr.GetNewPoolState(t.Context(), got, pool.GetNewPoolStateParams{Logs: []types.Log{better}})
	require.NoError(t, err)
	var after Extra
	require.NoError(t, json.Unmarshal([]byte(capped.Extra), &after))
	require.True(t, after.AsksTruncated)
	require.Len(t, after.Asks, 1)
	require.Equal(t, int32(-204356), after.Asks[0].Level)
	require.Equal(t, "1500000000000000", capped.Reserves[0])

	// Past the tail of a truncated side, a placement and its cancel change no tracked level. The tracker has no RPC
	// client here, so a snapshot would fail.
	placedPastTail := place
	placedPastTail.BlockNumber = 103
	canceledPastTail := place
	canceledPastTail.BlockNumber = 104
	canceledPastTail.Data = bytes.Clone(place.Data)
	params, result := canceledPastTail.Data[92:124], canceledPastTail.Data[124:156]
	clear(result)
	copy(result[1:4], params[15:18])  // previousLevel
	copy(result[4:18], params[18:32]) // removed
	clear(params[18:32])              // size
	for _, lg := range []types.Log{placedPastTail, canceledPastTail} {
		next, err := tr.GetNewPoolState(t.Context(), capped, pool.GetNewPoolStateParams{Logs: []types.Log{lg}})
		require.NoError(t, err)
		require.Equal(t, capped.Extra, next.Extra)
		require.Equal(t, lg.BlockNumber, next.BlockNumber)
		capped = next
	}
}

func TestTrackerSchedulesUntrackedAndQuietBooks(t *testing.T) {
	t.Parallel()
	cfg := validMainnetConfig()
	tr, err := NewPoolTracker(&cfg, nil)
	require.NoError(t, err)
	book, err := buildBookEntityPool(&cfg, common.HexToAddress(cfg.LimitOrders), common.Address{},
		common.HexToAddress(mainnetUSDCAddr), 1_000)
	require.NoError(t, err)

	// A new book, and one that a reset cleared, keep asking for their first read until it succeeds.
	require.NotZero(t, tr.NextBootstrapAt(*book))
	reset, ok := tr.ResetPoolState(*book, 100)
	require.True(t, ok)
	require.NotZero(t, tr.NextBootstrapAt(reset))
	book.Extra = `{"tracked":true}`
	require.Zero(t, tr.NextBootstrapAt(*book))

	// The refresh comes before the age at which the simulator rejects the book, which was stored at discovery.
	book.Reserves = entity.PoolReserves{"1", "0"}
	require.Equal(t, int64(1_045), tr.NextUpdateAt(*book))
	tr.cfg.MaxAgeSec = 600
	require.Equal(t, int64(1_045), tr.NextUpdateAt(*book))
	tr.cfg.MaxAgeSec = 20
	require.Equal(t, int64(1_015), tr.NextUpdateAt(*book))
}

func TestConfigAndFactoryRejectUnrouteableBooks(t *testing.T) {
	t.Parallel()
	cfg := validMainnetConfig()
	cfg.MaxLevelsPerSide = ^uint64(0)
	require.ErrorIs(t, cfg.validate(), ErrInvalidConfig)
	cfg.MaxLevelsPerSide = 0
	cfg.Pairs = []PairConfig{{TokenA: valueobject.NativeAddress, TokenB: mainnetWETHAddr}}
	require.ErrorIs(t, cfg.validate(), ErrInvalidConfig)
	cfg.Pairs = nil
	factory, err := NewPoolFactory(poolfactory.PoolsDecoderParams[Config]{Cfg: &cfg})
	require.NoError(t, err)
	lg := types.Log{Address: common.HexToAddress(cfg.LimitOrders), Data: hexutil.MustDecode(mainnetPlaceLogHex)}
	invalid := []types.Log{lg, lg, lg, lg}
	invalid[0].Removed = true
	invalid[1].Address = common.Address{}
	invalid[2].Topics = []common.Hash{{}}
	invalid[3].Data = bytes.Clone(lg.Data)
	copy(invalid[3].Data[40:60], common.HexToAddress(mainnetWETHAddr).Bytes())
	for _, event := range invalid {
		result, err := factory.DecodePoolCreated(event)
		require.NoError(t, err)
		require.Nil(t, result)
	}
	lg.Data = lg.Data[:64]
	_, err = factory.DecodePoolCreated(lg)
	require.ErrorIs(t, err, ErrInvalidLog)
}
