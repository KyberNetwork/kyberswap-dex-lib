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
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	utilabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestPoolTrackerUsesCollateralIssuance(t *testing.T) {
	t.Parallel()

	const (
		transmuter = "0x1250304f66404cd153fa39388ddcdaec7e0f1707"
		usde       = "0x5d3a1ff2b6bab83b63cd9ad0787074081a52ef34"
		usdp       = "0xbe65f0f410a72bec163dc65d46c83699e957d588"
		block      = 53407824
	)
	collateralIssued, _ := new(big.Int).SetString("1673760232219904626", 10)
	totalIssued, _ := new(big.Int).SetString("341614003100762111500864", 10)
	collateralBalance, _ := new(big.Int).SetString("162783252507989628677", 10)
	stablecoinCap, _ := new(big.Int).SetString("500000000000000000000000", 10)
	hyperparameters, err := HyperparametersArgument.Pack(big.NewInt(0), big.NewInt(0))
	require.NoError(t, err)

	var packedState [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(packedState[:16])
	totalIssued.FillBytes(packedState[16:])
	responder := testutil.NewMethodResponder(t, transmuterABI, utilabi.Erc20ABI, storageReaderABI)
	responder.Set("getCollateralList", []common.Address{common.HexToAddress(usde)}).
		Set("getCollateralInfo", CollateralInfo{
			IsMintLive:        1,
			IsBurnLive:        1,
			Decimals:          18,
			NormalizedStables: collateralIssued,
			XFeeMint:          []uint64{0},
			YFeeMint:          []int64{0},
			XFeeBurn:          []uint64{1_000_000_000},
			YFeeBurn:          []int64{0},
			ManagerData:       ManagerData{SubCollaterals: []common.Address{}},
		}).
		Set("getOracle", uint8(EXTERNAL), uint8(STABLE), []byte{}, []byte{}, hyperparameters).
		Set("getIssuedByCollateral", collateralIssued, totalIssued).
		Set("getStablecoinCap", stablecoinCap).
		Set("balanceOf", collateralBalance).
		Set("getTotalIssued", totalIssued).
		Set("extsload", [2][32]byte{packedState, {}})
	node := testutil.NewNodeStub(t, 999, block, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})

	tracked, err := NewPoolTracker(&Config{Transmuter: transmuter}, node.Client()).GetNewPoolState(
		t.Context(), entity.Pool{
			Address:  transmuter,
			Exchange: string(valueobject.ExchangeParallelParallelizer),
			Type:     DexType,
			Tokens:   []*entity.PoolToken{{Address: usdp, Decimals: 18}},
			Reserves: []string{"0"},
		}, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	tracked.Tokens[0].Decimals = 18

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Equal(t, collateralIssued.String(), extra.Transmuter.Collaterals[usde].StablecoinsFromCollateral.String())
	require.Equal(t, totalIssued.String(), extra.Transmuter.Collaterals[usde].StablecoinsIssued.String())
	require.Equal(t, totalIssued.String(), extra.Transmuter.TotalStablecoinIssued.String())

	simulator, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	aboveIssuance := new(big.Int).Add(collateralIssued, big.NewInt(1)).String()
	testutil.TestCalcAmountOut(t, simulator, map[int]map[int]map[string]string{
		0: {1: {
			"1000000000000000000": "1000000000000000000",
		}},
		1: {0: {
			"1000000000000000000":     "1000000000000000000",
			collateralIssued.String(): collateralIssued.String(),
			aboveIssuance:             "",
			"3000000000000000000":     "",
		}},
	})
}

// The oracle multicall must carry each Chainlink feed's updatedAt and configured stalePeriod into
// Extra, and the simulator must gate quotes on them exactly as LibOracle.readChainlinkFeed does.
func TestPoolTrackerReadsChainlinkStaleness(t *testing.T) {
	t.Parallel()

	const (
		transmuter = "0x1250304f66404cd153fa39388ddcdaec7e0f1707"
		usde       = "0x5d3a1ff2b6bab83b63cd9ad0787074081a52ef34"
		usdp       = "0xbe65f0f410a72bec163dc65d46c83699e957d588"
		feed       = "0x4c9edd5852cd905f086c759e8383e09bff1e68b3"
		block      = 53407824
		updatedAt  = 1796715407
	)
	collateralIssued, _ := new(big.Int).SetString("1673760232219904626", 10)
	totalIssued, _ := new(big.Int).SetString("341614003100762111500864", 10)
	hyperparameters, err := HyperparametersArgument.Pack(big.NewInt(0), big.NewInt(0))
	require.NoError(t, err)
	oracleData, err := ChainlinkArgument.Pack(
		[]common.Address{common.HexToAddress(feed)}, []uint32{90000}, []uint8{1}, []uint8{8}, uint8(0))
	require.NoError(t, err)

	var packedState [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(packedState[:16])
	totalIssued.FillBytes(packedState[16:])
	responder := testutil.NewMethodResponder(t, transmuterABI, utilabi.Erc20ABI, storageReaderABI, chainlinkABI)
	responder.Set("getCollateralList", []common.Address{common.HexToAddress(usde)}).
		Set("getCollateralInfo", CollateralInfo{
			IsMintLive:        1,
			IsBurnLive:        1,
			Decimals:          18,
			NormalizedStables: collateralIssued,
			XFeeMint:          []uint64{0},
			YFeeMint:          []int64{0},
			XFeeBurn:          []uint64{1_000_000_000},
			YFeeBurn:          []int64{0},
			ManagerData:       ManagerData{SubCollaterals: []common.Address{}},
		}).
		Set("getOracle", uint8(CHAINLINK_FEEDS), uint8(STABLE), oracleData, []byte{}, hyperparameters).
		Set("getIssuedByCollateral", collateralIssued, totalIssued).
		Set("getStablecoinCap", new(big.Int).Mul(big.NewInt(500000), big.NewInt(1e18))).
		Set("balanceOf", new(big.Int).Mul(big.NewInt(1000), big.NewInt(1e18))).
		Set("getTotalIssued", totalIssued).
		Set("extsload", [2][32]byte{packedState, {}}).
		Set("latestRoundData", big.NewInt(1), big.NewInt(100000000), big.NewInt(updatedAt),
			big.NewInt(updatedAt), big.NewInt(1))
	node := testutil.NewNodeStub(t, 999, block, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})

	tracked, err := NewPoolTracker(&Config{Transmuter: transmuter}, node.Client()).GetNewPoolState(
		t.Context(), entity.Pool{
			Address:  transmuter,
			Exchange: string(valueobject.ExchangeParallelParallelizer),
			Type:     DexType,
			Tokens:   []*entity.PoolToken{{Address: usdp, Decimals: 18}},
			Reserves: []string{"0"},
		}, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	tracked.Tokens[0].Decimals = 18

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	cl := extra.Transmuter.Collaterals[usde].Config.OracleFeed.Chainlink
	require.NotNil(t, cl)
	require.Equal(t, []uint64{updatedAt}, cl.UpdatedAt)
	require.Equal(t, []uint32{90000}, cl.StalePeriods)
	require.Equal(t, "100000000", cl.Answers[0].Dec())

	simulator, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	mint := pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usde, Amount: big.NewInt(1e18)},
		TokenOut:      usdp,
	}
	simulator.quoteAt = updatedAt + 90000
	_, err = simulator.CalcAmountOut(mint)
	require.NoError(t, err)
	simulator.quoteAt = updatedAt + 90001
	_, err = simulator.CalcAmountOut(mint)
	require.ErrorIs(t, err, ErrInvalidChainlinkRate)
}

// The tracker reads the packed normalizer word from the Parallelizer storage position; zero in
// both slots (the node answered without applying the override, or an unknown layout) must fail
// closed like an override rejection, never fall back to the legacy nil-normalizer path.
func TestTrackerReadsNormalizerSlot(t *testing.T) {
	t.Parallel()
	const (
		transmuter = "0x1250304f66404cd153fa39388ddcdaec7e0f1707"
		usde       = "0x5d3a1ff2b6bab83b63cd9ad0787074081a52ef34"
		usdp       = "0xbe65f0f410a72bec163dc65d46c83699e957d588"
	)
	nst, _ := new(big.Int).SetString("341614003100762111500864", 10)
	hyperparameters, err := HyperparametersArgument.Pack(big.NewInt(0), big.NewInt(0))
	require.NoError(t, err)
	packed := new(uint256.Int).Lsh(uint256.MustFromDecimal(forkNormalizer), 128)
	packed.Or(packed, uint256.MustFromBig(nst))

	responder := testutil.NewMethodResponder(t, transmuterABI, utilabi.Erc20ABI, storageReaderABI)
	responder.Set("getCollateralList", []common.Address{common.HexToAddress(usde)}).
		Set("getCollateralInfo", CollateralInfo{
			IsMintLive: 1, IsBurnLive: 1, Decimals: 18, NormalizedStables: nst,
			XFeeMint: []uint64{0}, YFeeMint: []int64{0}, XFeeBurn: []uint64{1_000_000_000}, YFeeBurn: []int64{0},
			ManagerData: ManagerData{SubCollaterals: []common.Address{}},
		}).
		Set("getOracle", uint8(EXTERNAL), uint8(STABLE), []byte{}, []byte{}, hyperparameters).
		Set("getIssuedByCollateral", nst, nst).
		Set("getStablecoinCap", big.NewInt(1)).
		Set("balanceOf", big.NewInt(1)).
		Set("getTotalIssued", nst).
		Set("extsload", [2][32]byte{packed.Bytes32(), {}})
	node := testutil.NewNodeStub(t, 999, 53407824, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	poolIn := entity.Pool{
		Address: transmuter, Exchange: string(valueobject.ExchangeParallelParallelizer), Type: DexType,
		Tokens:   []*entity.PoolToken{{Address: usdp, Decimals: 18}},
		Reserves: []string{"0"},
	}
	tracked, err := NewPoolTracker(&Config{Transmuter: transmuter}, node.Client()).GetNewPoolState(
		t.Context(), poolIn, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Equal(t, forkNormalizer, extra.Transmuter.Normalizer.Dec())
	require.Equal(t, "341614003100762111500864", extra.Transmuter.NormalizedStables.Dec())

	responder.Set("extsload", [2][32]byte{})
	tracked, err = NewPoolTracker(&Config{Transmuter: transmuter}, node.Client()).GetNewPoolState(
		t.Context(), tracked, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	require.Equal(t, entity.PoolReserves{"0", "0"}, tracked.Reserves)
	extra = Extra{}
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Empty(t, extra.Transmuter.Collaterals)
	sim, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: usde, Amount: big.NewInt(1e18)},
		TokenOut:      usdp,
	})
	require.Error(t, err)
}

// anglePackedState packs ts.normalizedStables|normalizer (100e18, BASE_27) into the Angle slot,
// matching trackerResponder's issuance; the Parallel slot reads zero on an Angle deployment.
func anglePackedState() [2][32]byte {
	var angleSlot [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(angleSlot[:16])
	decBig("100000000000000000000").FillBytes(angleSlot[16:])
	return [2][32]byte{{}, angleSlot}
}

func trackerResponder(t *testing.T) *testutil.MethodResponder {
	t.Helper()
	hyperparameters, err := HyperparametersArgument.Pack(big.NewInt(0), big.NewInt(0))
	require.NoError(t, err)
	responder := testutil.NewMethodResponder(t, transmuterABI, utilabi.Erc20ABI, storageReaderABI)
	responder.Set("getCollateralList", []common.Address{common.HexToAddress(trackedCollat)}).
		Set("getCollateralInfo", CollateralInfo{
			IsMintLive: 1, IsBurnLive: 1, Decimals: 18, OnlyWhitelisted: 1,
			NormalizedStables: decBig("100000000000000000000"),
			XFeeMint:          []uint64{0}, YFeeMint: []int64{0},
			XFeeBurn: []uint64{1_000_000_000}, YFeeBurn: []int64{0},
			ManagerData: ManagerData{SubCollaterals: []common.Address{}},
		}).
		Set("getOracle", uint8(STABLE), uint8(STABLE), []byte{}, []byte{}, hyperparameters).
		Set("getIssuedByCollateral", decBig("100000000000000000000"), decBig("100000000000000000000")).
		Set("getStablecoinCap", decBig("1000000000000000000000")).
		Set("balanceOf", decBig("1000000000000000000000")).
		Set("getTotalIssued", decBig("100000000000000000000"))
	return responder
}

func trackTrackedPool(t *testing.T, node *testutil.NodeStub) entity.Pool {
	t.Helper()
	tracked, err := NewPoolTracker(&Config{Transmuter: trackedTransmuter}, node.Client()).GetNewPoolState(
		t.Context(), entity.Pool{
			Address: trackedTransmuter, Exchange: "angle-transmuter-usd", Type: DexType,
			Tokens:   []*entity.PoolToken{{Address: trackedStable, Decimals: 18}},
			Reserves: []string{"0"},
		}, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	return tracked
}

// Angle transmuters keep TransmuterStorage at keccak256("diamond.standard.transmuter.storage")-1;
// the Parallel slot reads 0 there. The tracker must read both positions and keep the Angle one.
func TestTrackerReadsAngleSlot(t *testing.T) {
	t.Parallel()
	responder := trackerResponder(t).Set("extsload", anglePackedState())
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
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

// A pinned block can be pruned or lag on a node: the whole refresh reruns once, pinned to a freshly
// read head, never falling back to unpinned reads that could mix blocks.
func TestTrackerRetriesRefreshAtFreshHead(t *testing.T) {
	t.Parallel()
	const (
		staleHead = 26592286
		freshHead = 26592290
	)
	responder := trackerResponder(t).Set("extsload", anglePackedState())
	var tags []string
	node := testutil.NewNodeStub(t, 42161, staleHead, func(c testutil.NodeCall) ([]byte, error) {
		tags = append(tags, c.Tag)
		if c.Block == staleHead {
			return nil, errors.New("header not found")
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	client := headAdvanceClient(t, node, staleHead, freshHead)
	tracked, err := NewPoolTracker(&Config{Transmuter: trackedTransmuter}, client).GetNewPoolState(
		t.Context(), entity.Pool{
			Address: trackedTransmuter, Exchange: "angle-transmuter-usd", Type: DexType,
			Tokens:   []*entity.PoolToken{{Address: trackedStable, Decimals: 18}},
			Reserves: []string{"0"},
		}, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	require.Equal(t, uint64(freshHead), tracked.BlockNumber)
	require.NotEmpty(t, tags)
	for _, tag := range tags {
		require.NotEqual(t, "latest", tag)
	}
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
	_, err := NewPoolTracker(&Config{Transmuter: trackedTransmuter}, client).GetNewPoolState(
		t.Context(), entity.Pool{
			Address: trackedTransmuter, Exchange: "angle-transmuter-usd", Type: DexType,
			Tokens:   []*entity.PoolToken{{Address: trackedStable, Decimals: 18}},
			Reserves: []string{"0"},
		}, pool.GetNewPoolStateParams{},
	)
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
	tracked, err := NewPoolTracker(&Config{Transmuter: trackedTransmuter}, node.Client()).GetNewPoolState(
		t.Context(), entity.Pool{
			Address: trackedTransmuter, Exchange: "angle-transmuter-usd", Type: DexType,
			Tokens:   []*entity.PoolToken{{Address: trackedStable, Decimals: 18}},
			Reserves: []string{"123", "456"},
		}, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	require.Equal(t, 1, listCalls) // a confirmed revert fails closed on the first attempt, no retry
	require.Equal(t, entity.PoolReserves{"0", "0"}, tracked.Reserves)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Empty(t, extra.Transmuter.Collaterals)
	sim, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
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
	tracked, err := NewPoolTracker(&Config{Transmuter: trackedTransmuter}, client).GetNewPoolState(
		t.Context(), entity.Pool{
			Address: trackedTransmuter, Exchange: "angle-transmuter-usd", Type: DexType,
			Tokens:   []*entity.PoolToken{{Address: trackedStable, Decimals: 18}},
			Reserves: []string{"0"},
		}, pool.GetNewPoolStateParams{},
	)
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
	healthyNode := testutil.NewNodeStub(t, 1, staleHead, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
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
	tracked, err := NewPoolTracker(&Config{Transmuter: trackedTransmuter}, client).GetNewPoolState(
		t.Context(), healthy, pool.GetNewPoolStateParams{},
	)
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
	hyperparameters, err := HyperparametersArgument.Pack(big.NewInt(0), big.NewInt(0))
	require.NoError(t, err)
	var packedState [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(packedState[:16])
	decBig("100000000000000000000").FillBytes(packedState[16:])

	responder := testutil.NewMethodResponder(t, transmuterABI, utilabi.Erc20ABI, storageReaderABI, pythABI)
	responder.Set("getCollateralList", []common.Address{common.HexToAddress(trackedCollat)}).
		Set("getCollateralInfo", CollateralInfo{
			IsMintLive: 1, IsBurnLive: 1, Decimals: 18,
			NormalizedStables: decBig("100000000000000000000"),
			XFeeMint:          []uint64{0}, YFeeMint: []int64{0},
			XFeeBurn: []uint64{1_000_000_000}, YFeeBurn: []int64{0},
			ManagerData: ManagerData{SubCollaterals: []common.Address{}},
		}).
		Set("getOracle", uint8(PYTH), uint8(STABLE), oracleData, []byte{}, hyperparameters).
		Set("getIssuedByCollateral", decBig("100000000000000000000"), decBig("100000000000000000000")).
		Set("getStablecoinCap", decBig("1000000000000000000000")).
		Set("balanceOf", decBig("1000000000000000000000")).
		Set("getTotalIssued", decBig("100000000000000000000")).
		Set("extsload", [2][32]byte{packedState, {}}).
		Set("getPriceUnsafe", struct {
			Price       int64
			Conf        uint64
			Expo        int32
			PublishTime *big.Int
		}{Price: -1, Conf: 0, Expo: -8, PublishTime: big.NewInt(publishTime)})
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	tracked := trackTrackedPool(t, node)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Zero(t, extra.Transmuter.Collaterals[trackedCollat].Config.OracleFeed.Pyth.PythState[0].Price.Sign())

	sim, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	sim.quoteAt = publishTime
	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: trackedCollat, Amount: big.NewInt(1e18)},
		TokenOut:      trackedStable,
	})
	require.ErrorIs(t, err, ErrInvalidRate)
}
