package nabla

import (
	"context"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
	utilabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolListTrackerTestSuite struct {
	suite.Suite

	lister  *PoolsListUpdater
	tracker *PoolTracker
}

func (ts *PoolListTrackerTestSuite) SetupTest() {
	rpcClient := ethrpc.New("https://berachain.drpc.org").
		SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11"))

	config := Config{
		DexId:       DexType,
		ChainId:     valueobject.ChainIDBerachain,
		Portal:      "0x1F917Fe724F186a1fFA7744A73afed18C335b9eC",
		Whitelisted: "0x8756fd992569e0389bf357eb087f5827f364d2a4",
	}

	ts.lister = NewPoolsListUpdater(&config, rpcClient)
	ts.tracker = NewPoolTracker(&config, rpcClient)
}

func (ts *PoolListTrackerTestSuite) TestGetNewPoolState() {
	pools, _, err := ts.lister.GetNewPools(context.Background(), nil)
	require.NoError(ts.T(), err)
	require.Greater(ts.T(), len(pools), 0)

	for _, p := range pools {
		newPoolState, err := ts.tracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{
			Logs: []types.Log{
				{
					// PriceFeedUpdate
					Address: common.HexToAddress("0x6d6190Da8fD73E0C911929DED2D6B47cE066e441"),
					Topics: []common.Hash{
						common.HexToHash("0xd06a6b7f4918494b3719217d1802786c1f5112a6c1d88fe2cfec00b4584f6aec"),
						common.HexToHash("0xe62df6c8b4a85fe1a67db44dc12de5db330f7ac66b72dc658afedf0f4a415b43"),
					},
					Data: common.FromHex("0x00000000000000000000000000000000000000000000000000000000694c90bd000000000000000000000000000000000000000000000000000007f684fca8a00000000000000000000000000000000000000000000000000000000000000000"),
				},
				{
					// ReserveUpdated
					Address: common.HexToAddress("0xe971445787dcb0bb577610126287ded493dddae7"),
					Topics: []common.Hash{
						common.HexToHash("0x736a4a5812ced57865d349f18ffc358079c6b479326c0dfd1dae30c465b1daf2"),
					},
					Data: common.FromHex("0x00000000000000000000000000000000000000000000000000000004ff89c5a900000000000000000000000000000000000000000000000000000004ffb8521a00000000000000000000000000000000000000000000000000000009fe47c170"),
				},
				{
					// SwapFeesSet
					Address: common.HexToAddress("0xe971445787dcb0bb577610126287ded493dddae7"),
					Topics: []common.Hash{
						common.HexToHash("0xd51891e6ac27da6065760e4843c63beb01795531a5c017b29f959a4c1055c498"),
						common.HexToHash("0x0000000000000000000000008f7447a6a04857855caf75ecb1600d2984a7285d"),
					},
					Data: common.FromHex("0x000000000000000000000000000000000000000000000000000000000000008700000000000000000000000000000000000000000000000000000000000000b40000000000000000000000000000000000000000000000000000000000000087"),
				},
			},
		})
		require.NoError(ts.T(), err)

		poolBytes, err := json.Marshal(newPoolState)
		require.NoError(ts.T(), err)
		ts.T().Log(string(poolBytes))
	}
}

func TestPoolListTrackerTestSuite(t *testing.T) {
	t.Parallel()

	test.SkipCI(t)

	suite.Run(t, new(PoolListTrackerTestSuite))
}

// nablaRPC is a fake node at block 100 for a router with two assets in the same state.
type nablaRPC struct {
	t                 *testing.T
	assets, swapPools []common.Address
	oracle, feeProv   common.Address
}

func (n *nablaRPC) Call(_ context.Context, arg map[string]json.RawMessage, _ string) (hexutil.Bytes, error) {
	payload := arg["input"]
	if len(payload) == 0 {
		payload = arg["data"]
	}
	var data hexutil.Bytes
	require.NoError(n.t, json.Unmarshal(payload, &data))

	method, err := utilabi.Multicall3ABI.MethodById(data)
	require.NoError(n.t, err)
	args, err := method.Inputs.Unpack(data[4:])
	require.NoError(n.t, err)

	type call struct {
		Target   common.Address
		CallData []byte
	}
	type result struct {
		Success    bool
		ReturnData []byte
	}
	var raw [][]byte
	var results []result
	for _, c := range *abi.ConvertType(args[len(args)-1], new([]call)).(*[]call) {
		out := n.answer(c.CallData)
		raw = append(raw, out)
		results = append(results, result{Success: true, ReturnData: out})
	}
	if method.Name == "aggregate" {
		return method.Outputs.Pack(big.NewInt(100), raw)
	}
	require.Equal(n.t, "tryBlockAndAggregate", method.Name)
	return method.Outputs.Pack(big.NewInt(100), common.Hash{}, results)
}

func (n *nablaRPC) answer(data []byte) []byte {
	for _, a := range []abi.ABI{portalABI, RouterABI, swapPoolABI, oracleABI, feeProvABI} {
		method, err := a.MethodById(data)
		if err != nil {
			continue
		}
		values := map[string][]any{
			"getRouterAssets":           {n.assets},
			"oracleAdapter":             {n.oracle},
			"poolByAsset":               {n.swapPools[max(0, slices.Index(n.assets, common.BytesToAddress(data[4:])))]},
			"getAssetPrice":             {big.NewInt(222)},
			"getFee":                    {big.NewInt(33), big.NewInt(44)},
			"reserve":                   {big.NewInt(7)},
			"reserveWithSlippage":       {big.NewInt(8)},
			"totalLiabilities":          {big.NewInt(9)},
			"maxCoverageRatioForSwapIn": {big.NewInt(200)},
			"swapFees":                  {big.NewInt(100), big.NewInt(900), big.NewInt(0)},
		}[method.Name]
		out, err := method.Outputs.Pack(values...)
		require.NoError(n.t, err, method.Name)
		return out
	}
	require.FailNow(n.t, "unexpected call", "%x", data)
	return nil
}

// HyperEVM's oracle adapter emits no event, so only updates without an event keep prices fresh there. They can carry a
// zero log.
func TestPoolTracker_ZeroLogUpdate(t *testing.T) {
	t.Parallel()

	node := &nablaRPC{
		t:         t,
		assets:    []common.Address{{0xa1}, {0xa2}},
		swapPools: []common.Address{{0xb1}, {0xb2}},
		oracle:    common.Address{0xc1},
		feeProv:   common.Address{0xd1},
	}
	server := rpc.NewServer()
	defer server.Stop()
	require.NoError(t, server.RegisterName("eth", node))
	tracker := NewPoolTracker(&Config{DexId: DexType}, ethrpc.NewWithClient(ethclient.NewClient(rpc.DialInProc(server))).
		SetMulticallContract(common.Address{0xee}))

	staleSince := time.Now().Add(-time.Hour).Unix()
	extra := Extra{Oracle: node.oracle, PriceTimestamp: staleSince}
	p := entity.Pool{Address: "0xf100000000000000000000000000000000000000", Type: DexType, BlockNumber: 90}
	for i, asset := range node.assets {
		p.Tokens = append(p.Tokens, &entity.PoolToken{Address: hexutil.Encode(asset[:]), Decimals: 18, Swappable: true})
		np := baseSnapshot().frPool
		np.Address, np.Meta.FeeProvider = node.swapPools[i], node.feeProv
		extra.Pools = append(extra.Pools, np)
	}
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)
	p.Extra = string(extraBytes)
	require.Equal(t, staleSince+10, tracker.NextUpdateAt(p))
	_, err = NewPoolSimulatorWith(p, MaxAge)
	require.ErrorIs(t, err, ErrStalePrice)

	p, err = tracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{Logs: []types.Log{{}}})
	require.NoError(t, err)

	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	for _, np := range extra.Pools {
		require.Equal(t, "222", np.State.Price.Dec())
		require.Equal(t, "7", np.State.Reserve.Dec())
		require.Equal(t, uint64(33), np.Meta.SwapInFee)
	}
	require.Equal(t, uint64(100), p.BlockNumber)
	require.InDelta(t, time.Now().Unix()+10, tracker.NextUpdateAt(p), 2)
	_, err = NewPoolSimulatorWith(p, MaxAge)
	require.NoError(t, err)
}
