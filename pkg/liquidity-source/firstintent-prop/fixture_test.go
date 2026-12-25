package firstintentprop

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	testPriceSource = "0x9f90fbc66dd25774e7537e35c17ef3406aa834e3"
	testPair        = "0x745d6745c178590bb13b2a8692fbe8cce9de5836"
	testVault       = "0x1cd7d5cd8e846f46be29be74e8b8090a84083353"
	testRegistry    = "0x71a120cbbf3ce7cd910a3c50ff77afc62735687e"
	testExecutor    = "0x8f10b468b06c6fd214b65f87778827f7d113f996"
	testTSLA        = "0x322f0929c4625ed5bad873c95208d54e1c003b2d"
	testUSDG        = "0x5fc5360d0400a0fd4f2af552add042d716f1d168"

	testStaticExtra = `{"vault":"` + testVault + `","lotSize":"10000000000000000","routerRegistry":"` + testRegistry +
		`","routerFeature":"2"}`
)

// chain is the state of the TSLA/USDG pair on Robinhood Chain that the tracker reads.
type chain struct {
	block, timestamp uint64
	// own is the chain's own block number where the multicall's is the parent chain's.
	own             uint64
	price           rpcPrice
	taken           rpcTaken
	caller          rpcCaller
	room, inventory map[string]string
	feature         rpcFeature
	// failing is the method whose call reverts.
	failing string
}

func levels(offsetsAndLots ...int64) (l [maxLevels]rpcLevel) {
	for i := range l {
		l[i].Lots = new(big.Int)
		if 2*i < len(offsetsAndLots) {
			l[i] = rpcLevel{Offset: uint16(offsetsAndLots[2*i]), Lots: big.NewInt(offsetsAndLots[2*i+1])}
		}
	}
	return l
}

// deployed is the pair at block 144723283, with the executor in its caller table.
func deployed() *chain {
	return &chain{
		block: 144723283, timestamp: 1798011310,
		price: rpcPrice{
			Mid: big.NewInt(390360000), Version: 2097, WrittenAt: big.NewInt(1798011308), Ttl: 30, Widen: 5,
			Bids: levels(454, 5), Asks: levels(403, 4),
			SeenBid: big.NewInt(80000000000000000), SeenAsk: big.NewInt(79045494347568528), Live: true,
		},
		taken:     rpcTaken{Bid: big.NewInt(80000000000000000), Ask: big.NewInt(79045494347568528)},
		caller:    rpcCaller{Allowed: true},
		room:      map[string]string{testTSLA: "40954505652431472", testUSDG: "20000000"},
		inventory: map[string]string{testTSLA: "40954505652431472", testUSDG: "85551853"},
		feature: rpcFeature{
			Previous: common.HexToAddress("0x9b86f2a57c693d7c3013992cb4d858f4c3dd32f0"),
			Current:  common.HexToAddress("0x0baa5c5de5ecfa2bc654abb829d60adbd0ea172a"),
		},
	}
}

func (c *chain) respond(t testing.TB) func(common.Address, []byte) (bool, []byte) {
	return func(_ common.Address, data []byte) (bool, []byte) {
		token := hexutil.Encode(data[max(len(data)-20, 0):])
		outputs := map[string][]any{
			"pairs": {[]common.Address{common.HexToAddress(testPair)}}, "priceOf": {c.price},
			"token0": {common.HexToAddress(testTSLA)}, "token1": {common.HexToAddress(testUSDG)},
			"vault": {common.HexToAddress(testVault)}, "lotSize": {big.NewInt(1e16)},
			"routerRegistry": {common.HexToAddress(testRegistry)}, "routerFeature": {bignumber.Two},
			"taken": {c.taken.Bid, c.taken.Ask}, "callerOf": {c.caller.Allowed, c.caller.Markup},
			"payoutRoom": {bignumber.NewBig(c.room[token])}, "reserveOf": {bignumber.NewBig(c.inventory[token])},
			"getFeature":     {c.feature.Previous, c.feature.Current, c.feature.Next, c.feature.Paused},
			"arbBlockNumber": {new(big.Int).SetUint64(c.own)},
		}
		for _, contract := range []abi.ABI{priceSourceABI, pairABI, vaultABI, routerRegistryABI, arbSysABI} {
			if method, err := contract.MethodById(data[:4]); err == nil && method.Name != c.failing {
				packed, err := method.Outputs.Pack(outputs[method.Name]...)
				require.NoError(t, err, method.Name)
				return true, packed
			}
		}
		return false, nil
	}
}

func testConfig() *Config {
	return &Config{DexID: DexType, PriceSource: testPriceSource, KyberExecutor: testExecutor}
}

func listedPool() entity.Pool {
	return entity.Pool{
		Address: testPair, Exchange: DexType, Type: DexType, Reserves: entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: testTSLA, Decimals: 18, Swappable: true}, {Address: testUSDG, Decimals: 6, Swappable: true}},
		Extra: "{}", StaticExtra: testStaticExtra,
	}
}

// track is the pair as the tracker stores it, stamped with the time of its block.
func track(t testing.TB, c *chain) entity.Pool {
	t.Helper()
	return trackOn(t, testConfig(), c)
}

// trackOn is track with the tracker configured as cfg.
func trackOn(t testing.TB, cfg *Config, c *chain) entity.Pool {
	t.Helper()
	stub := testutil.NewMulticallStub(t, c.respond(t)).At(c.block, c.timestamp)
	tracker, err := NewPoolTracker(cfg, stub.Client())
	require.NoError(t, err)
	p, err := tracker.GetNewPoolState(t.Context(), listedPool(), pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	p.Timestamp = int64(c.timestamp)
	return p
}

// simulate quotes at the time of the block.
func simulate(t testing.TB, c *chain) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: track(t, c)})
	require.NoError(t, err)
	return sim
}

func amt(token, dec string) pool.TokenAmt {
	return pool.TokenAmt{Token: token, Amount: *uint256.MustFromDecimal(dec)}
}
