package angletransmuter

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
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

// The tracker reads the packed normalizer word from the Parallelizer storage position; a zero
// slot (missing/corrupt read) must leave the fields nil so the simulator falls back to BASE_27.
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
		t.Context(), poolIn, pool.GetNewPoolStateParams{},
	)
	require.NoError(t, err)
	extra = Extra{}
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Nil(t, extra.Transmuter.Normalizer)
	require.Nil(t, extra.Transmuter.NormalizedStables)
	sim, err := NewPoolSimulator(tracked)
	require.NoError(t, err)
	require.Equal(t, BASE_27, sim.Transmuter.getNormalizer())
}

func trackerResponder(t *testing.T, angleSlot [32]byte) *testutil.MethodResponder {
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
		Set("getTotalIssued", decBig("100000000000000000000")).
		Set("extsload", [2][32]byte{{}, angleSlot})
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
	var angleSlot [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(angleSlot[:16])
	decBig("100000000000000000000").FillBytes(angleSlot[16:])
	responder := trackerResponder(t, angleSlot)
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

// The oracle multicall must be pinned to the block the collateral list came from.
func TestTrackerPinsOracleMulticallBlock(t *testing.T) {
	t.Parallel()
	responder := trackerResponder(t, [32]byte{})
	var tags []string
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		tags = append(tags, c.Tag)
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	trackTrackedPool(t, node)
	require.Len(t, tags, 3)
	require.Equal(t, "latest", tags[0])
	require.Equal(t, hexutil.EncodeUint64(26592286), tags[1])
	require.Equal(t, hexutil.EncodeUint64(26592286), tags[2])
}

// A node that rejects code overrides must not stop pool updates: the tracker retries the oracle
// reads without the reader and falls back to the legacy (nil normalizer) path.
func TestTrackerFallsBackWhenOverridesRejected(t *testing.T) {
	t.Parallel()
	var angleSlot [32]byte
	new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil).FillBytes(angleSlot[:16])
	responder := trackerResponder(t, angleSlot)
	readerSelector := storageReaderABI.Methods["extsload"].ID
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		if bytes.Contains(c.Data, readerSelector) {
			return nil, testutil.Revert(nil) // node rejects the code-override reader call
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	tracked := trackTrackedPool(t, node)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Nil(t, extra.Transmuter.Normalizer)
	require.Equal(t, "100000000000000000000", extra.Transmuter.TotalStablecoinIssued.Dec())
	require.True(t, extra.Transmuter.Collaterals[trackedCollat].OnlyWhitelisted)
}

// Pruned or load-balanced nodes may not serve the pinned block. The tracker must retry unpinned
// instead of failing the whole refresh.
func TestTrackerFallsBackWhenPinnedBlockUnavailable(t *testing.T) {
	t.Parallel()
	responder := trackerResponder(t, [32]byte{})
	var tags []string
	node := testutil.NewNodeStub(t, 1, 26592286, func(c testutil.NodeCall) ([]byte, error) {
		tags = append(tags, c.Tag)
		if c.Tag != "latest" {
			return nil, testutil.Revert(nil) // node cannot serve the pinned historical block
		}
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})
	tracked := trackTrackedPool(t, node)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(tracked.Extra), &extra))
	require.Equal(t, "100000000000000000000", extra.Transmuter.TotalStablecoinIssued.Dec())
	require.Equal(t, []string{"latest", hexutil.EncodeUint64(26592286), "latest", hexutil.EncodeUint64(26592286), "latest"}, tags)
}
