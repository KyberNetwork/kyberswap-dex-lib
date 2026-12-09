package angletransmuter

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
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
