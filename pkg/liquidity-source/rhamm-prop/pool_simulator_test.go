package rhammprop

import (
	"math/big"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Live snapshot: Robinhood (4663), vault 0xDbFB…36ee, NVDA = assetId 16, block 127908362.
// quote(16, buy, amountIn, 0) at that block; the same values come from
// `cast call --block 127908362 … quote(uint8,bool,uint256,uint32)`.
const (
	liveVault    = "0xdbfbb8bc811d0b01c94ade27ca1d6c8411c836ee"
	liveNVDA     = "0xd0601ce157db5bdc3162bbac2a2c8af5320d9eec"
	liveUSDG     = "0x5fc5360d0400a0fd4f2af552add042d716f1d168"
	liveBlock    = 127908362
	liveBuySize  = int64(1e9) // 1000 USDG, 6 decimals
	liveSellSize = int64(1e18)
	liveSellOut  = "154062668"
)

func liveLadders() [2][]ladder.Point {
	return [2][]ladder.Point{
		// NVDA in -> USDG out
		{{1e18, 154062668}, {5e18, 770145398}},
		// USDG in -> NVDA out
		{{1e9, 6468769398124202750}},
	}
}

func livePool(t *testing.T, ladders [2][]ladder.Point, ts int64) entity.Pool {
	t.Helper()
	return entity.Pool{
		Address:  syntheticPoolAddress(DexType, liveNVDA, liveUSDG),
		Exchange: DexType,
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: liveNVDA, Decimals: 18, Swappable: true},
			{Address: liveUSDG, Decimals: 6, Swappable: true},
		},
		Reserves:    entity.PoolReserves{"15000000000000000000", "2500000000"},
		Extra:       mustJSON(t, ladder.Extra{Ladders: ladders}),
		StaticExtra: mustJSON(t, StaticExtra{Vault: liveVault, AssetID: 16}),
		BlockNumber: liveBlock,
		Timestamp:   ts,
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func newSim(t *testing.T, ladders [2][]ladder.Point, ts int64) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{
		EntityPool: livePool(t, ladders, ts),
		Opts:       pool.FactoryOpts{StaleCheck: true},
	})
	require.NoError(t, err)
	return sim
}

func quoteLive(t *testing.T, sim pool.IPoolSimulator, tokenIn, tokenOut string, amountIn int64) (*pool.CalcAmountOutResult, error) {
	t.Helper()
	return sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: big.NewInt(amountIn)},
		TokenOut:      tokenOut,
		Limit:         swaplimit.NewInventory(DexType, sim.CalculateLimit()),
	})
}

// TestLiveSnapshot_BothDirections pins the simulator to the vault's gross quotes at one block:
// a buy of 1000 USDG and a sell of 1 NVDA. A wrong direction map or decimal scale would fail.
func TestLiveSnapshot_BothDirections(t *testing.T) {
	sim := newSim(t, liveLadders(), time.Now().Unix())

	res, err := quoteLive(t, sim, liveUSDG, liveNVDA, liveBuySize)
	require.NoError(t, err)
	// Ladder samples are float64, so the buy matches the chain to float precision, not wei.
	assert.InDelta(t, 6468769398124202750.0, float64(res.TokenAmountOut.Amount.Int64()), 1e6, "buy NVDA with 1000 USDG")

	res, err = quoteLive(t, sim, liveNVDA, liveUSDG, liveSellSize)
	require.NoError(t, err)
	assert.Equal(t, liveSellOut, res.TokenAmountOut.Amount.String(), "sell 1 NVDA for USDG")
}

// TestCalcAmountIn_RoundTrip: exact-out must invert exact-in across the live ladders, both directions.
func TestCalcAmountIn_RoundTrip(t *testing.T) {
	sim := newSim(t, liveLadders(), time.Now().Unix())
	testutil.TestCalcAmountIn(t, sim)
}

// TestLiveSnapshot_PausedHasNoLadder checks the tracker's pause handling: a paused asset has
// empty ladders, so the simulator rejects every quote in both directions.
func TestLiveSnapshot_PausedHasNoLadder(t *testing.T) {
	sim := newSim(t, [2][]ladder.Point{}, time.Now().Unix())
	_, err := quoteLive(t, sim, liveNVDA, liveUSDG, liveSellSize)
	require.Error(t, err)
	_, err = quoteLive(t, sim, liveUSDG, liveNVDA, liveBuySize)
	require.Error(t, err)
}

// TestLiveSnapshot_BeyondLadderRejected: the vault reverts BestandZuKlein for oversized input;
// the ladder must not extrapolate past its last probed point.
func TestLiveSnapshot_BeyondLadderRejected(t *testing.T) {
	sim := newSim(t, liveLadders(), time.Now().Unix())
	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: liveNVDA, Amount: new(big.Int).Mul(big.NewInt(10), big.NewInt(liveSellSize))},
		TokenOut:      liveUSDG,
		Limit:         swaplimit.NewInventory(DexType, sim.CalculateLimit()),
	})
	require.Error(t, err)
}

// TestLiveSnapshot_StaleGate: when StaleCheck is on, a ladder older than maxAge is rejected;
// the indexer runs with StaleCheck off and must still accept it.
func TestLiveSnapshot_StaleGate(t *testing.T) {
	old := time.Now().Add(-maxAge - time.Minute).Unix()
	_, err := NewPoolSimulator(pool.FactoryParams{
		EntityPool: livePool(t, liveLadders(), old),
		Opts:       pool.FactoryOpts{StaleCheck: true},
	})
	require.ErrorIs(t, err, ladder.ErrStale)

	_, err = NewPoolSimulator(pool.FactoryParams{
		EntityPool: livePool(t, liveLadders(), old),
		Opts:       pool.FactoryOpts{StaleCheck: false},
	})
	require.NoError(t, err)
}

// TestGas_Measured: a zero gas estimate makes the router favour this pool, so the simulator must
// report the measured average of the sell (159090) and buy (163584) swaps through the executor.
func TestGas_Measured(t *testing.T) {
	sim := newSim(t, liveLadders(), time.Now().Unix())
	res, err := quoteLive(t, sim, liveNVDA, liveUSDG, liveSellSize)
	require.NoError(t, err)
	assert.Equal(t, (159090+163584)/2, int(res.Gas))
}
