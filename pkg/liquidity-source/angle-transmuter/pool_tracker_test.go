package angletransmuter

import (
	"bytes"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	gethabi "github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	utilabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Parallel tracker shape: StablecoinsFromCollateral is the per-collateral issuance and
// StablecoinsIssued / TotalStablecoinIssued the total (getIssuedByCollateral's two returns), so a
// burn above the collateral's own issuance is rejected while one below it quotes.
func TestPoolTrackerUsesCollateralIssuance(t *testing.T) {
	t.Parallel()
	collateralIssued := decBig("1673760232219904626")
	totalIssued := decBig("341614003100762111500864")
	var packedState [32]byte
	BASE_27.ToBig().FillBytes(packedState[:16])
	totalIssued.FillBytes(packedState[16:])
	info := trackerCollateralInfo(collateralIssued)
	info.OnlyWhitelisted = 0
	responder := trackerResponder(t).
		Set("getCollateralInfo", info).
		Set("getIssuedByCollateral", collateralIssued, totalIssued).
		Set("getTotalIssued", totalIssued).
		Set("extsload", [2][32]byte{packedState, {}})

	tracked, err := trackWith(t, trackerNode(t, 53407824, responder).Client(), trackedPoolIn())
	require.NoError(t, err)
	tracked.Tokens[0].Decimals = 18

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	collat := extra.Transmuter.Collaterals[trackedCollat]
	require.Equal(t, collateralIssued.String(), collat.StablecoinsFromCollateral.String())
	require.Equal(t, totalIssued.String(), collat.StablecoinsIssued.String())
	require.Equal(t, totalIssued.String(), extra.Transmuter.TotalStablecoinIssued.String())

	simulator, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: simulator}, map[int]map[int]map[string]string{
		0: {1: {"1000000000000000000": "1000000000000000000"}},
		1: {0: {
			"1000000000000000000":     "1000000000000000000",
			collateralIssued.String(): collateralIssued.String(),
			new(big.Int).Add(collateralIssued, big.NewInt(1)).String(): "",
		}},
	})
}

// The oracle multicall must carry each Chainlink feed's updatedAt and configured stalePeriod into
// Extra, and the simulator must gate quotes on them exactly as LibOracle.readChainlinkFeed does.
func TestPoolTrackerReadsChainlinkStaleness(t *testing.T) {
	t.Parallel()
	const (
		feed      = "0x4c9edd5852cd905f086c759e8383e09bff1e68b3"
		updatedAt = 1796715407
	)
	oracleData, err := ChainlinkArgument.Pack(
		[]common.Address{common.HexToAddress(feed)}, []uint32{90000}, []uint8{1}, []uint8{8}, uint8(0))
	require.NoError(t, err)
	responder := trackerResponder(t, chainlinkABI).Set("extsload", anglePackedState()).
		Set("getOracle", uint8(CHAINLINK_FEEDS), uint8(STABLE), oracleData, []byte{}, hyperparametersPacked(t)).
		Set("latestRoundData", big.NewInt(1), big.NewInt(100000000), big.NewInt(updatedAt),
			big.NewInt(updatedAt), big.NewInt(1))

	tracked, err := trackWith(t, trackerNode(t, 53407824, responder).Client(), trackedPoolIn())
	require.NoError(t, err)
	tracked.Tokens[0].Decimals = 18

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	cl := extra.Transmuter.Collaterals[trackedCollat].Config.OracleFeed.Chainlink
	require.NotNil(t, cl)
	require.Equal(t, []uint64{updatedAt}, cl.UpdatedAt)
	require.Equal(t, []uint32{90000}, cl.StalePeriods)
	require.Equal(t, "100000000", cl.Answers[0].Dec())

	simulator, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	mint := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(1e18)},
		TokenOut:      trackedStable,
	}
	simulator.quoteAt = updatedAt + 90000
	_, err = testutil.LegacySim{IPoolSim: simulator}.CalcAmountOut(mint)
	require.NoError(t, err)
	simulator.quoteAt = updatedAt + 90001
	_, err = testutil.LegacySim{IPoolSim: simulator}.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidChainlinkRate)
}

// Zero in both slots (the node answered without applying the code override, or an unknown storage
// layout) must fail closed like an override rejection: the pool is stored unquotable (zero
// reserves, no collaterals), never on the legacy nil-normalizer path.
func TestTrackerZeroNormalizerStoresUnquotable(t *testing.T) {
	t.Parallel()
	responder := trackerResponder(t).Set("extsload", [2][32]byte{})
	tracked, err := trackWith(t, trackerNode(t, 53407824, responder).Client(), trackedPoolIn())
	require.NoError(t, err)
	require.Equal(t, entity.PoolReserves{"0"}, tracked.Reserves)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Empty(t, extra.Transmuter.Collaterals)
}

// trackedPoolIn is the pool the tracker refreshes: the collaterals and reserves are read from chain.
func trackedPoolIn() entity.Pool {
	return entity.Pool{
		Address: trackedTransmuter, Exchange: "angle-transmuter-usd", Type: DexType,
		Tokens:   []*entity.PoolToken{{Address: trackedStable, Decimals: 18}},
		Reserves: []string{"0"},
	}
}

func trackWith(t *testing.T, client *ethrpc.Client, in entity.Pool) (entity.Pool, error) {
	t.Helper()
	return NewPoolTracker(&Config{Transmuter: trackedTransmuter}, client).GetNewPoolState(
		t.Context(), in, pool.GetNewPoolStateParams{})
}

// trackerNode serves the responder through Multicall3 at the given head.
func trackerNode(t *testing.T, head uint64, responder *testutil.MethodResponder) *testutil.NodeStub {
	t.Helper()
	return testutil.NewNodeStub(t, 1, head, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
}

func hyperparametersPacked(t *testing.T) []byte {
	t.Helper()
	packed, err := HyperparametersArgument.Pack(big.NewInt(0), big.NewInt(0))
	require.NoError(t, err)
	return packed
}

// abiCollateralInfo is CollateralInfo with the big.Int that the mock's geth ABI packer takes.
type abiCollateralInfo struct {
	IsManaged, IsMintLive, IsBurnLive, Decimals, OnlyWhitelisted uint8
	NormalizedStables                                            *big.Int
	XFeeMint                                                     []uint64
	YFeeMint                                                     []int64
	XFeeBurn                                                     []uint64
	YFeeBurn                                                     []int64
	OracleConfig, WhitelistData                                  []byte
	ManagerData                                                  ManagerData
}

func trackerCollateralInfo(normalizedStables *big.Int) abiCollateralInfo {
	return abiCollateralInfo{
		IsMintLive: 1, IsBurnLive: 1, Decimals: 18, OnlyWhitelisted: 1,
		NormalizedStables: normalizedStables,
		XFeeMint:          []uint64{0}, YFeeMint: []int64{0},
		XFeeBurn: []uint64{1_000_000_000}, YFeeBurn: []int64{0},
		ManagerData: ManagerData{SubCollaterals: []common.Address{}},
	}
}

// anglePackedState packs ts.normalizedStables|normalizer (100e18, BASE_27) into the Angle slot,
// matching trackerResponder's issuance; the Parallel slot reads zero on an Angle deployment.
func anglePackedState() [2][32]byte {
	var angleSlot [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(angleSlot[:16])
	decBig("100000000000000000000").FillBytes(angleSlot[16:])
	return [2][32]byte{{}, angleSlot}
}

// trackerResponder answers a one-collateral Angle deployment (STABLE oracle, 100e18 issued); tests
// override single methods with Set. extraABIs adds the oracle feed ABIs a test reads.
func trackerResponder(t *testing.T, extraABIs ...gethabi.ABI) *testutil.MethodResponder {
	t.Helper()
	responder := testutil.NewMethodResponder(t,
		append([]gethabi.ABI{transmuterABI, utilabi.Erc20ABI, storageReaderABI}, extraABIs...)...)
	responder.Set("getCollateralList", []common.Address{common.HexToAddress(trackedCollat)}).
		Set("getCollateralInfo", trackerCollateralInfo(decBig("100000000000000000000"))).
		Set("getOracle", uint8(STABLE), uint8(STABLE), []byte{}, []byte{}, hyperparametersPacked(t)).
		Set("getIssuedByCollateral", decBig("100000000000000000000"), decBig("100000000000000000000")).
		Set("getStablecoinCap", decBig("1000000000000000000000")).
		Set("balanceOf", decBig("1000000000000000000000")).
		Set("getTotalIssued", decBig("100000000000000000000"))
	return responder
}

func trackTrackedPool(t *testing.T, node *testutil.NodeStub) entity.Pool {
	t.Helper()
	tracked, err := trackWith(t, node.Client(), trackedPoolIn())
	require.NoError(t, err)
	return tracked
}

// Angle transmuters keep TransmuterStorage at keccak256("diamond.standard.transmuter.storage")-1;
// the Parallel slot reads 0 there. The tracker must read both positions and keep the Angle one.
func TestTrackerReadsAngleSlot(t *testing.T) {
	t.Parallel()
	responder := trackerResponder(t).Set("extsload", anglePackedState())
	node := trackerNode(t, 26592286, responder)
	tracked := trackTrackedPool(t, node)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.NotNil(t, extra.Transmuter.Normalizer)
	require.Equal(t, BASE_27.Dec(), extra.Transmuter.Normalizer.Dec())
	require.Equal(t, "100000000000000000000", extra.Transmuter.NormalizedStables.Dec())
	require.True(t, extra.Transmuter.IsAngle)
	require.True(t, extra.Transmuter.Collaterals[trackedCollat].OnlyWhitelisted)
}

// Every read of a refresh is pinned to the RPC head (eth_blockNumber) and the snapshot is labeled
// with it: on Arbitrum the multicall's Solidity block.number is the L1 number, and an unpinned
// ("latest") read can land on a different block than the pinned ones.
func TestTrackerPinsRefreshToRPCHead(t *testing.T) {
	t.Parallel()
	const (
		rpcHead = 532236710 // Arbitrum L2 head
		l1Block = 26604240  // the multicall's Solidity block.number on Arbitrum
	)
	responder := trackerResponder(t).Set("extsload", anglePackedState())
	var tags []string
	node := testutil.NewNodeStub(t, 42161, rpcHead, func(c testutil.NodeCall) ([]byte, error) {
		tags = append(tags, c.Tag)
		ret, _, err := testutil.Multicall(*c.To, c.Data, l1Block, 1, responder.Respond)
		return ret, err
	})
	tracked := trackTrackedPool(t, node)
	require.Equal(t, uint64(rpcHead), tracked.BlockNumber)
	require.NotEmpty(t, tags)
	for _, tag := range tags {
		require.Equal(t, hexutil.EncodeUint64(rpcHead), tag)
	}
}

// headAdvanceClient wraps a NodeStub, answering eth_blockNumber from heads (one per call, the last
// repeated) and forwarding everything else, so a refresh can see the head move between attempts.
func headAdvanceClient(t *testing.T, node *testutil.NodeStub, heads ...uint64) *ethrpc.Client {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if !assert.NoError(t, json.Unmarshal(body, &req)) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "eth_blockNumber" {
			n := heads[min(int(calls.Add(1))-1, len(heads)-1)]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID, "result": hexutil.Uint64(n),
			})
			return
		}
		resp, err := http.Post(node.URL, "application/json", bytes.NewReader(body))
		if !assert.NoError(t, err) {
			return
		}
		defer func() { _ = resp.Body.Close() }()
		_, err = io.Copy(w, resp.Body)
		assert.NoError(t, err)
	}))
	t.Cleanup(srv.Close)
	return ethrpc.New(srv.URL).SetMulticallContract(testutil.Multicall3)
}

// After the one retry the refresh returns the error instead of looping or going unpinned.
func TestTrackerRetryIsBounded(t *testing.T) {
	t.Parallel()
	var listCalls int
	node := testutil.NewNodeStub(t, 42161, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		if bytes.Contains(c.Data, transmuterABI.Methods["getCollateralList"].ID) {
			listCalls++
		}
		return nil, errors.New("header not found")
	})
	client := headAdvanceClient(t, node, 26592286, 26592290)
	_, err := trackWith(t, client, trackedPoolIn())
	require.Error(t, err)
	require.Equal(t, 2, listCalls)
}

// A node that ignores the code override runs the real transmuter code, which has no extsload:
// the reader call reverts inside the multicall (a node ANSWERED). The pool must be stored
// unquotable (zero reserves, empty transmuter state), never on the legacy nil-normalizer path
// whose denormalized cap approximation can quote a swap the deployed cap check reverts.
func TestTrackerUnquotableWhenReaderCallFails(t *testing.T) {
	t.Parallel()
	responder := trackerResponder(t) // no extsload answer: the reader call fails alone
	var listCalls int
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		if bytes.Contains(c.Data, transmuterABI.Methods["getCollateralList"].ID) {
			listCalls++
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		if err != nil {
			// A real node bubbles the failed subcall's revert out of Multicall3.aggregate.
			return nil, testutil.Revert(nil)
		}
		return ret, nil
	})
	in := trackedPoolIn()
	in.Reserves = []string{"123", "456"}
	tracked, err := trackWith(t, node.Client(), in)
	require.NoError(t, err)
	require.Equal(t, 1, listCalls) // a confirmed revert fails closed on the first attempt, no retry
	require.Equal(t, entity.PoolReserves{"0", "0"}, tracked.Reserves)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Empty(t, extra.Transmuter.Collaterals)
	sim, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(1e18)},
		TokenOut:      trackedStable,
	})
	require.Error(t, err)
}

// A node that rejects the code override at the RPC level fails the whole multicall on both
// attempts. The same multicall without the reader succeeds at the same block, telling a persistent
// rejection apart from an outage, and the tracker stores the pool unquotable.
func TestTrackerUnquotableWhenOverridesRejectedAtRPC(t *testing.T) {
	t.Parallel()
	var angleSlot [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(angleSlot[:16])
	responder := trackerResponder(t).Set("extsload", [2][32]byte{{}, angleSlot})
	readerSelector := storageReaderABI.Methods["extsload"].ID
	var readerCalls int
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		if bytes.Contains(c.Data, readerSelector) {
			readerCalls++
			return nil, errors.New("state override is not supported")
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	tracked := trackTrackedPool(t, node)
	require.Equal(t, 2, readerCalls) // unquotable only after the reader failed on both attempts
	require.Equal(t, entity.PoolReserves{"0"}, tracked.Reserves)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Empty(t, extra.Transmuter.Collaterals)
}

// A persistent outage (the oracle reads fail with and without the reader) is not an override
// rejection: the refresh returns the error and pool-service keeps the last good state, instead of
// storing a healthy pool unquotable.
func TestTrackerOutageReturnsError(t *testing.T) {
	t.Parallel()
	const feed = "0x4c9edd5852cd905f086c759e8383e09bff1e68b3"
	oracleData, err := ChainlinkArgument.Pack(
		[]common.Address{common.HexToAddress(feed)}, []uint32{90000}, []uint8{1}, []uint8{8}, uint8(0))
	require.NoError(t, err)
	responder := trackerResponder(t, chainlinkABI).Set("extsload", anglePackedState()).
		Set("getOracle", uint8(CHAINLINK_FEEDS), uint8(STABLE), oracleData, []byte{}, hyperparametersPacked(t))
	feedSelector := chainlinkABI.Methods["latestRoundData"].ID
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		if bytes.Contains(c.Data, feedSelector) {
			return nil, errors.New("503 service unavailable")
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	in := trackedPoolIn()
	tracked, err := trackWith(t, node.Client(), in)
	require.Error(t, err)
	require.Equal(t, in, tracked)
}

// A transient RPC error on the reader multicall (lagging LB backend, 429, timeout) must not wipe
// a healthy pool to unquotable: the refresh returns the error, the retry loop reruns the whole
// refresh at a fresh head, and the pool keeps its collaterals and reserves.
func TestTrackerTransientReaderErrorKeepsPool(t *testing.T) {
	t.Parallel()
	const (
		staleHead = 26592286
		freshHead = 26592290
	)
	responder := trackerResponder(t).Set("extsload", anglePackedState())
	readerSelector := storageReaderABI.Methods["extsload"].ID
	node := testutil.NewNodeStub(t, 1, staleHead, func(c testutil.NodeCall) ([]byte, error) {
		if c.Block == staleHead && bytes.Contains(c.Data, readerSelector) {
			return nil, errors.New("header not found")
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	client := headAdvanceClient(t, node, staleHead, freshHead)
	tracked, err := trackWith(t, client, trackedPoolIn())
	require.NoError(t, err)
	require.Equal(t, uint64(freshHead), tracked.BlockNumber)
	require.Equal(t, entity.PoolReserves{"1000000000000000000000", defaultReserve}, tracked.Reserves)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.NotEmpty(t, extra.Transmuter.Collaterals)
	require.Equal(t, BASE_27.Dec(), extra.Transmuter.Normalizer.Dec())
}

// An attempt-0 failure BEFORE the reader multicall (getCollateralList, state TryAggregate) is not
// a reader failure: one transient reader error on attempt 1 must return the error and keep the
// healthy pool, not fail closed on the reader's first attempt.
func TestTrackerEarlyFailureThenReaderErrorKeepsPool(t *testing.T) {
	t.Parallel()
	const (
		staleHead = 26592286
		freshHead = 26592290
	)
	responder := trackerResponder(t).Set("extsload", anglePackedState())
	healthyNode := trackerNode(t, staleHead, responder)
	healthy := trackTrackedPool(t, healthyNode)

	readerSelector := storageReaderABI.Methods["extsload"].ID
	node := testutil.NewNodeStub(t, 1, staleHead, func(c testutil.NodeCall) ([]byte, error) {
		if c.Block == staleHead {
			return nil, errors.New("header not found") // attempt 0 fails at getCollateralList
		}
		if bytes.Contains(c.Data, readerSelector) {
			return nil, errors.New("429 too many requests") // attempt 1: first reader failure
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	client := headAdvanceClient(t, node, staleHead, freshHead)
	tracked, err := trackWith(t, client, healthy)
	require.Error(t, err)
	require.Equal(t, healthy, tracked)
}

// LibOracle.readPythFeed reverts InvalidRate on price <= 0. The tracker must keep the sign at the
// ABI boundary: a negative getPriceUnsafe price becomes zero in Extra so the simulator rejects the
// quote, instead of wrapping through uint64 into a huge positive price that quotes.
func TestTrackerRejectsNonPositivePythPrice(t *testing.T) {
	t.Parallel()
	const publishTime = 1796715407
	var feedID [32]byte
	feedID[0] = 0x76
	oracleData, err := PythArgument.Pack(common.HexToAddress("0x4305fb66699c3b2702d4d05cf36551390a4c69fc"),
		[][32]byte{feedID}, []uint32{90000}, []uint8{1}, uint8(0))
	require.NoError(t, err)
	responder := trackerResponder(t, pythABI).Set("extsload", anglePackedState()).
		Set("getOracle", uint8(PYTH), uint8(STABLE), oracleData, []byte{}, hyperparametersPacked(t)).
		Set("getPriceUnsafe", struct {
			Price       int64
			Conf        uint64
			Expo        int32
			PublishTime *big.Int
		}{Price: -1, Conf: 0, Expo: -8, PublishTime: big.NewInt(publishTime)})
	tracked := trackTrackedPool(t, trackerNode(t, 26592286, responder))
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Zero(t, extra.Transmuter.Collaterals[trackedCollat].Config.OracleFeed.Pyth.PythState[0].Price.Sign())

	sim, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	sim.quoteAt = publishTime
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(1e18)},
		TokenOut:      trackedStable,
	})
	require.ErrorIs(t, err, ErrInvalidRate)
}
