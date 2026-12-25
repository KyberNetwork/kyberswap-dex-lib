package uniswapv2

import (
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax/tokentaxtest"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestExtraWithoutTaxInfo(t *testing.T) {
	t.Parallel()

	encoded, err := json.Marshal(Extra{Fee: 30, FeePrecision: 10000})
	require.NoError(t, err)
	assert.JSONEq(t, `{"fee":30,"feePrecision":10000}`, string(encoded))
}

type probedTax = tokentaxtest.Tax

// taxProbeTracker is a tracker whose node answers the tax probe with taxes, recording its arguments.
func taxProbeTracker(t *testing.T, cfg tokentax.Config, taxes ...probedTax) (*PoolTracker, *atomic.Int32, *[]any) {
	t.Helper()
	node := tokentaxtest.NewNode(t, tokentax.ProbeContract, 1, 100, tokentaxtest.Answer(t, tokentax.ProbeContract, taxes...), nil)
	return &PoolTracker{config: &Config{ChainID: valueobject.ChainIDEthereum, TokenTax: cfg}, ethrpcClient: node.Client()},
		&node.Calls, &node.Args
}

// trackTokenTax hands tokentax.Track the pair itself as a V2 venue, with both its tokens.
func TestTrackTokenTax(t *testing.T) {
	t.Parallel()
	const (
		pair   = "0x0000000000000000000000000000000000000002"
		token0 = "0x1111111111111111111111111111111111111111"
		token1 = "0x2222222222222222222222222222222222222222"
		now    = 1_000_000
	)
	p := entity.Pool{Address: pair, Tokens: []*entity.PoolToken{{Address: token0}, {Address: token1}}}
	block := big.NewInt(77)

	t.Run("on by default: the pair, both tokens, at the block", func(t *testing.T) {
		tracker, calls, args := taxProbeTracker(t, tokentax.Config{},
			probedTax{0, uint256.NewInt(0), uint256.NewInt(0)}, probedTax{0, uint256.NewInt(0), uint256.NewInt(500)})
		got := tracker.trackTokenTax(t.Context(), p, Extra{}, block, now)
		assert.Equal(t, &tokentax.TaxInfo{Token: token1, BuyTaxBps: uint256.NewInt(0), SellTaxBps: uint256.NewInt(500),
			NextCheckAt:   now + tokentax.MinCheckInterval,
			CheckInterval: tokentax.MinCheckInterval, Block: 77, ProbeVersion: tokentax.CurrentProbeVersion}, got)
		assert.Equal(t, int32(1), calls.Load())
		assert.Equal(t, uint8(tokentax.VenueV2Pair), (*args)[0])
		assert.Equal(t, common.HexToAddress(pair), (*args)[1])
		assert.Equal(t, []common.Address{common.HexToAddress(token0), common.HexToAddress(token1)}, (*args)[2])
	})

	t.Run("off by default where the detector never ran; on there when set", func(t *testing.T) {
		tracker, calls, _ := taxProbeTracker(t, tokentax.Config{})
		tracker.config.ChainID = valueobject.ChainIDSonic
		assert.Nil(t, tracker.trackTokenTax(t.Context(), p, Extra{}, block, now))
		assert.Zero(t, calls.Load())

		tracker.config.TokenTax = tokentax.Config{Enabled: lo.ToPtr(true)}
		assert.NotNil(t, tracker.trackTokenTax(t.Context(), p, Extra{}, block, now))
		assert.Equal(t, int32(1), calls.Load())
	})

	t.Run("turned off", func(t *testing.T) {
		tracker, calls, _ := taxProbeTracker(t, tokentax.Config{Enabled: lo.ToPtr(false)})
		assert.Nil(t, tracker.trackTokenTax(t.Context(), p, Extra{TaxInfo: &tokentax.TaxInfo{}}, block, now))
		assert.Zero(t, calls.Load())
	})

	t.Run("a pool without exactly 2 tokens is not tracked", func(t *testing.T) {
		tracker, calls, _ := taxProbeTracker(t, tokentax.Config{})
		assert.Nil(t, tracker.trackTokenTax(t.Context(), entity.Pool{Address: pair,
			Tokens: []*entity.PoolToken{{Address: token0}}}, Extra{}, block, now))
		assert.Zero(t, calls.Load())
	})

	t.Run("the stored tax is what Track is given: not due, unprobed", func(t *testing.T) {
		tracker, calls, _ := taxProbeTracker(t, tokentax.Config{})
		stored := &tokentax.TaxInfo{NextCheckAt: now + 1,
			CheckInterval: 3600}
		assert.Same(t, stored, tracker.trackTokenTax(t.Context(), p, Extra{TaxInfo: stored}, block, now))
		assert.Zero(t, calls.Load())
	})

	// A Flap bump stored (sell 463 over the token's own 300) is undone before Track: kept as the base
	// rate when not due, and compared as it when due, so an unchanged tax still backs off.
	flapBumped := func(nextCheckAt int64) *tokentax.TaxInfo {
		return &tokentax.TaxInfo{Token: token1, BuyTaxBps: uint256.NewInt(0), SellTaxBps: uint256.NewInt(463),
			BaseSellTaxBps: uint256.NewInt(300), NextCheckAt: nextCheckAt, CheckInterval: 3600, Block: 70,
			ProbeVersion: tokentax.CurrentProbeVersion}
	}

	t.Run("a Flap bump stored, not due: the base sell tax, unprobed", func(t *testing.T) {
		tracker, calls, _ := taxProbeTracker(t, tokentax.Config{})
		stored := flapBumped(now + 1)
		got := tracker.trackTokenTax(t.Context(), p, Extra{TaxInfo: stored}, block, now)
		assert.Equal(t, uint64(300), got.SellTaxBps.Uint64())
		assert.Nil(t, got.BaseSellTaxBps)
		assert.Zero(t, calls.Load())
		assert.Equal(t, uint64(463), stored.SellTaxBps.Uint64(), "the stored record is not changed")
	})

	t.Run("a Flap bump stored, due, the same base tax: the wait doubles", func(t *testing.T) {
		tracker, calls, _ := taxProbeTracker(t, tokentax.Config{},
			probedTax{0, uint256.NewInt(0), uint256.NewInt(0)}, probedTax{0, uint256.NewInt(0), uint256.NewInt(300)})
		got := tracker.trackTokenTax(t.Context(), p, Extra{TaxInfo: flapBumped(now)}, block, now)
		assert.Equal(t, int32(1), calls.Load())
		assert.Equal(t, uint64(300), got.SellTaxBps.Uint64())
		assert.Equal(t, int64(7200), got.CheckInterval)
	})
}

// A dex's properties decode into Config as a config loader gives them (lowercased keys, durations as
// strings); tax tracking stays on unless set off.
func TestConfigTokenTaxFromProperties(t *testing.T) {
	t.Parallel()
	var cfg Config
	require.NoError(t, pool.PropertiesToStruct(map[string]any{
		"tokentax": map[string]any{"enabled": false, "mininterval": "30m"}}, &cfg))
	assert.False(t, cfg.TokenTax.On(true))
	assert.Equal(t, 30*time.Minute, cfg.TokenTax.MinInterval.Duration)
}

// The meta marks a swap whose output is buy-taxed, for the encoder.
func TestMetaBuyTaxed(t *testing.T) {
	t.Parallel()
	sim := &PoolSimulator{taxHandler: tokentax.NewHandler(&tokentax.TaxInfo{ProbeVersion: tokentax.CurrentProbeVersion, Token: "0xb", BuyTaxBps: uint256.NewInt(100)}),
		fee: uint256.NewInt(3), feePrecision: uint256.NewInt(1000)}
	assert.True(t, sim.GetMetaInfo("0xa", "0xb").(PoolMeta).BuyTaxed)
	assert.False(t, sim.GetMetaInfo("0xb", "0xa").(PoolMeta).BuyTaxed)
}

// A taxed swap is quoted on an exchange whose router has no fee-on-transfer swap as on any other: the
// tax never fails a quote.
func TestNoFOTExchangeQuotesTaxedSwaps(t *testing.T) {
	t.Parallel()
	sim := func(exchange string) *PoolSimulator {
		return &PoolSimulator{
			Sim:      pool.Sim{Info: pool.SimInfo{Exchange: exchange, Tokens: []string{"0xa", "0xb"}}},
			reserves: []uint256.Int{*uint256.NewInt(1e18), *uint256.NewInt(1e18)},
			fee:      uint256.NewInt(3), feePrecision: uint256.NewInt(1000),
			taxHandler: tokentax.NewHandler(&tokentax.TaxInfo{ProbeVersion: tokentax.CurrentProbeVersion, Token: "0xb", BuyTaxBps: uint256.NewInt(100),
				SellTaxBps: uint256.NewInt(100)}),
		}
	}
	mesh, uni := sim(valueobject.ExchangeMeshSwap), sim(valueobject.ExchangeUniSwap)
	for _, dir := range [][2]string{{"0xa", "0xb"}, {"0xb", "0xa"}} {
		in := testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: dir[0], Amount: big.NewInt(1e15)}, TokenOut: dir[1]}
		got, err := testutil.LegacySim{IPoolSim: mesh}.CalcAmountOut(in)
		require.NoError(t, err)
		want, err := testutil.LegacySim{IPoolSim: uni}.CalcAmountOut(in)
		require.NoError(t, err)
		assert.Equal(t, want.TokenAmountOut, got.TokenAmountOut)
		out := testutil.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: dir[1], Amount: big.NewInt(1e15)}, TokenIn: dir[0]}
		gotIn, err := testutil.LegacySim{IPoolSim: mesh}.CalcAmountIn(out)
		require.NoError(t, err)
		wantIn, err := testutil.LegacySim{IPoolSim: uni}.CalcAmountIn(out)
		require.NoError(t, err)
		assert.Equal(t, wantIn.TokenAmountIn, gotIn.TokenAmountIn)
	}
}

func TestNewPoolTracker_RejectsAMalformedQuoteSource(t *testing.T) {
	t.Parallel()
	_, err := NewPoolTracker(&Config{TokenTax: tokentax.Config{QuoteSource: "pm"}}, nil)
	assert.Error(t, err)
	_, err = NewPoolTracker(&Config{TokenTax: tokentax.Config{QuoteSource: "0x000000000004444c5dc75cB358380D2e3dE08A90"}}, nil)
	assert.NoError(t, err)
}
