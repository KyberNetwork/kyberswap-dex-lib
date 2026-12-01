package unipool

import (
	"context"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// NOTE: The tracker's main path (fetchState) hits an RPC node, so these tests
// focus on the pieces that DON'T require network: instantiation and the
// Extra ↔ JSON ↔ simulator round-trip the tracker is expected to produce.

func TestNewPoolTracker_Smoke(t *testing.T) {
	t.Parallel()
	tracker, err := NewPoolTracker(&Config{
		DexID:          "unipool",
		FactoryAddress: "0x1234567890123456789012345678901234567890",
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, tracker)
	assert.NotNil(t, tracker.config)
}

// TestTrackerProducedExtra_IsConsumedBySimulator verifies the contract between
// what the tracker serialises into entity.Pool.Extra and what NewPoolSimulator
// expects to read. The Extra struct is the only handover surface; if its
// shape ever drifts, this test will catch it.
func TestTrackerProducedExtra_IsConsumedBySimulator(t *testing.T) {
	t.Parallel()

	// Build the exact same Extra struct the tracker would serialise after a
	// successful fetchState (see pool_tracker.go GetNewPoolState).
	extra := Extra{
		Reserve0:              new(big.Int).SetUint64(1_000_000),
		Reserve1:              new(big.Int).SetUint64(2_000_000),
		VirtualReserve0In:     new(big.Int).SetUint64(1_100_000),
		VirtualReserve0Out:    new(big.Int).SetUint64(900_000),
		VirtualReserve1In:     new(big.Int).SetUint64(2_100_000),
		VirtualReserve1Out:    new(big.Int).SetUint64(1_900_000),
		LastUpdateTimestamp:   uint64(time.Now().Unix()),
		PriceDecay:            300,
		FeeLpBps:              25,
		FeePoolBps:            5,
		TotalBorrowed0:        new(big.Int).SetUint64(50_000),
		TotalBorrowed1:        new(big.Int).SetUint64(100_000),
		SwapPriceToleranceBps: 500,
		Lending:               noLoans(),
	}
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)

	entityPool := entity.Pool{
		Address:  "0xcccccccccccccccccccccccccccccccccccccccc",
		Exchange: "unipool",
		Type:     DexType,
		Reserves: entity.PoolReserves{"1000000", "2000000"},
		Tokens: []*entity.PoolToken{
			{Address: "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Swappable: true},
			{Address: "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Swappable: true},
		},
		Extra:       string(extraBytes),
		StaticExtra: `{"factoryAddress":"0x1234567890123456789012345678901234567890"}`,
		BlockNumber: 12345,
	}

	sim, err := NewPoolSimulator(entityPool)
	require.NoError(t, err)
	require.NotNil(t, sim)

	// Spot-check that all dynamic fields landed in the simulator.
	assert.Equal(t, "1000000", sim.reserve0.Dec())
	assert.Equal(t, "2000000", sim.reserve1.Dec())
	assert.Equal(t, "1100000", sim.vr0In.Dec())
	assert.Equal(t, "900000", sim.vr0Out.Dec())
	assert.Equal(t, "2100000", sim.vr1In.Dec())
	assert.Equal(t, "1900000", sim.vr1Out.Dec())
	assert.Equal(t, extra.LastUpdateTimestamp, sim.lastUpdateTimestamp)
	assert.Equal(t, uint64(300), sim.priceDecay)
	assert.Equal(t, "25", sim.feeLpBps.Dec())
	assert.Equal(t, "5", sim.feePoolBps.Dec())
	assert.Equal(t, "50000", sim.totalBorrowed0.Dec())
	assert.Equal(t, "100000", sim.totalBorrowed1.Dec())
	assert.Equal(t, uint16(500), sim.swapPriceToleranceBps)
}

// zeroExtra (used by both factory and list-updater at discovery time) must
// also be consumable by the simulator without crashing — even though it
// represents a not-yet-tracked pool with all-zero state.
func TestZeroExtra_IsConsumedBySimulator(t *testing.T) {
	t.Parallel()
	extra := zeroExtra()
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)

	entityPool := entity.Pool{
		Address: "0xc0ffeec0ffeec0ffeec0ffeec0ffeec0ffeec0ff",
		Type:    DexType,
		Tokens: []*entity.PoolToken{
			{Address: "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
			{Address: "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
		},
		Reserves: entity.PoolReserves{"0", "0"},
		Extra:    string(extraBytes),
	}
	sim, err := NewPoolSimulator(entityPool)
	require.NoError(t, err)
	require.NotNil(t, sim)
	assert.Equal(t, "0", sim.reserve0.Dec())
	assert.Equal(t, "0", sim.reserve1.Dec())
}

func readFixturePool(t *testing.T, path string) entity.Pool {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var p entity.Pool
	require.NoError(t, json.Unmarshal(raw, &p))
	return p
}

// A pool is read again with no event while loans are collateralised on Aave, whose index the collateral grows
// with changes on any Aave action. Everything else a swap reads changes with a pair or vault event, or with time
// alone in a way the simulator projects.
func TestPoolTracker_NextUpdateAt(t *testing.T) {
	t.Parallel()
	tracker, err := NewPoolTracker(&Config{FactoryAddress: uniPoolArbFactoryAddr}, nil)
	require.NoError(t, err)

	// EV/USD₮0: EV loans collateralised in USD₮0, held on Aave
	evUsdt0 := readFixturePool(t, kyberTxFixture)
	evUsdt0.Timestamp = 1_000
	assert.Equal(t, int64(1_000+aaveRefreshSeconds), tracker.NextUpdateAt(evUsdt0))

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(evUsdt0.Extra), &extra))
	// USD₮0 loans only, collateralised in idle EV
	extra.Lending.Sides[0].TotalLoans = uint256.NewInt(0)
	b, err := json.Marshal(extra)
	require.NoError(t, err)
	evUsdt0.Extra = string(b)
	assert.Zero(t, tracker.NextUpdateAt(evUsdt0))

	// tracked before its loan book: read it now
	extra.Lending = nil
	b, err = json.Marshal(extra)
	require.NoError(t, err)
	evUsdt0.Extra = string(b)
	assert.Equal(t, int64(1_000), tracker.NextUpdateAt(evUsdt0))
}

// The vault is the pool's dependency; its registration survives the refreshes.
func TestPoolTracker_Dependencies(t *testing.T) {
	t.Parallel()
	tracker, err := NewPoolTracker(&Config{FactoryAddress: uniPoolArbFactoryAddr}, nil)
	require.NoError(t, err)
	p := readFixturePool(t, kyberTxFixture)

	deps, stored, err := tracker.GetDependencies(context.Background(), p)
	require.NoError(t, err)
	assert.Equal(t, []string{"0xabd8dc06559634e59f6698c33a5e65e90e917b91"}, deps)
	assert.False(t, stored)

	require.NoError(t, tracker.SetDependenciesStored(&p, true))
	_, stored, err = tracker.GetDependencies(context.Background(), p)
	require.NoError(t, err)
	assert.True(t, stored)

	var static StaticExtra
	require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &static))
	require.NoError(t, writePoolState(&p, &rpcState{
		reserves:            reservesABI{Reserve0: big.NewInt(1), Reserve1: big.NewInt(2)},
		lastUpdateTimestamp: big.NewInt(0), priceDecay: big.NewInt(0), lending: noLoans(),
	}, static))
	_, stored, err = tracker.GetDependencies(context.Background(), p)
	require.NoError(t, err)
	assert.True(t, stored)

	// not tracked yet: no vault to depend on
	deps, stored, err = tracker.GetDependencies(context.Background(), entity.Pool{Extra: "{}"})
	require.NoError(t, err)
	assert.Empty(t, deps)
	assert.False(t, stored)
}

// tickHash is the vault's calcTickHash (checked against the deployed vault by TestTrackerLive_TickHash).
func TestTickHash(t *testing.T) {
	t.Parallel()
	usdt0, pair := common.HexToAddress(arbUSDTAddr), common.HexToAddress(uniPoolArbEVUSDTPair)
	assert.Equal(t, "0xb203fe4ca289494ff94bb2b0b3d64752cd6159f2792a42666aced39b192fe38f",
		tickHash(3677, big.NewInt(0), usdt0, pair).Hex())
	assert.Equal(t, "0x56933b1d965138c30222be9a3488d701c2b5ec0af0cd80f387e6578ee243d602",
		tickHash(-3604, big.NewInt(1), usdt0, pair).Hex())
}
