package firstintentprop

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestPoolTracker(t *testing.T) {
	t.Parallel()
	p := track(t, deployed())
	require.Equal(t, uint64(144723283), p.BlockNumber)
	require.Equal(t, entity.PoolReserves{"40954505652431472", "85551853"}, p.Reserves)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	require.Equal(t, Extra{
		Mid: *uint256.NewInt(390360000), WrittenAt: 1798011308, TTL: 30, Widen: 5, Live: true, Callable: true,
		Levels: [2][maxLevels]Level{
			{{Offset: 454, Size: *uint256.NewInt(50000000000000000)}},
			{{Offset: 403, Size: *uint256.NewInt(40000000000000000)}}},
		Room:      [2]uint256.Int{*uint256.NewInt(40954505652431472), *uint256.NewInt(20000000)},
		Inventory: [2]uint256.Int{*uint256.NewInt(40954505652431472), *uint256.NewInt(85551853)},
	}, extra)
}

// On an Arbitrum chain the multicall answers the parent chain's block number; the pool is stamped
// with the chain's own, which ArbSys answers, and is refused where ArbSys does not answer.
func TestPoolTracker_ArbitrumBlock(t *testing.T) {
	t.Parallel()
	cfg := testConfig()
	cfg.ChainID = valueobject.ChainIDRobinhood
	c := deployed()
	c.block, c.own = 26696451, 144723283
	p := trackOn(t, cfg, c)
	require.Equal(t, uint64(144723283), p.BlockNumber)
	require.Equal(t, entity.PoolReserves{"40954505652431472", "85551853"}, p.Reserves)

	c.failing = "arbBlockNumber"
	stub := testutil.NewMulticallStub(t, c.respond(t)).At(c.block, c.timestamp)
	tracker, err := NewPoolTracker(cfg, stub.Client())
	require.NoError(t, err)
	_, err = tracker.GetNewPoolState(t.Context(), listedPool(), pool.GetNewPoolStateParams{})
	require.ErrorIs(t, err, ErrInvalidState)
}

// What was taken beyond what the writer saw comes off the best levels first.
func TestPoolTracker_Unseen(t *testing.T) {
	t.Parallel()
	c := deployed()
	c.price.Bids = levels(100, 2, 150, 3, 200, 4)
	c.taken.Bid = big.NewInt(80000000000000000 + 25000000000000000)
	sim := simulate(t, c)
	require.Equal(t, [maxLevels]Level{{Offset: 100}, {Offset: 150, Size: *uint256.NewInt(25000000000000000)},
		{Offset: 200, Size: *uint256.NewInt(40000000000000000)}}, sim.Levels[0])
}

// Route finding skips a pair by its reserves: none when no swap goes through, and none of a token the
// pair does not pay out now. The inventory it shares stays whole.
func TestPoolTracker_Reserves(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(c *chain)
		want   entity.PoolReserves
	}{
		"no bids":         {func(c *chain) { c.price.Bids = levels() }, entity.PoolReserves{"40954505652431472", "0"}},
		"retracted":       {func(c *chain) { c.price.Bids, c.price.Asks = levels(), levels() }, entity.PoolReserves{"0", "0"}},
		"not live":        {func(c *chain) { c.price.Live = false }, entity.PoolReserves{"0", "0"}},
		"not admitted":    {func(c *chain) { c.caller.Allowed = false }, entity.PoolReserves{"0", "0"}},
		"registry paused": {func(c *chain) { c.feature.Paused = true }, entity.PoolReserves{"0", "0"}},
	} {
		c := deployed()
		tc.change(c)
		require.Equal(t, tc.want, track(t, c).Reserves, name)
		require.Equal(t, uint256.NewInt(85551853), simulate(t, c).CalcLimit()[testVault+":"+testUSDG], name)
	}
}

func TestPoolTracker_FailedRead(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"priceOf", "taken", "callerOf", "payoutRoom", "reserveOf"} {
		c := deployed()
		c.failing = method
		stub := testutil.NewMulticallStub(t, c.respond(t)).At(c.block, c.timestamp)
		tracker, err := NewPoolTracker(testConfig(), stub.Client())
		require.NoError(t, err)
		_, err = tracker.GetNewPoolState(t.Context(), listedPool(), pool.GetNewPoolStateParams{})
		require.ErrorIs(t, err, ErrInvalidState, method)
	}
}

func TestConfig(t *testing.T) {
	t.Parallel()
	cfg := &Config{PriceSource: common.HexToAddress(testPriceSource).Hex(), KyberExecutor: testExecutor}
	require.NoError(t, cfg.validate())
	require.Equal(t, testPriceSource, cfg.PriceSource)
	for _, bad := range []*Config{{}, {PriceSource: testPriceSource}, {KyberExecutor: testExecutor},
		{PriceSource: "0x12", KyberExecutor: testExecutor}, {PriceSource: testPriceSource, KyberExecutor: common.Address{}.Hex()}} {
		_, err := NewPoolTracker(bad, nil)
		require.ErrorIs(t, err, ErrInvalidConfig)
		_, err = NewPoolsListUpdater(bad, nil)
		require.ErrorIs(t, err, ErrInvalidConfig)
		_, err = NewEventParser(bad)
		require.ErrorIs(t, err, ErrInvalidConfig)
	}
}
