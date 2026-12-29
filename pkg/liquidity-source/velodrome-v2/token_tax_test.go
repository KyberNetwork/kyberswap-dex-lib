package velodromev2

import (
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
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
)

const (
	aeroWETH  = "0x4200000000000000000000000000000000000006"
	aeroDEGEN = "0xde5ed76e7c05ec5e4572cfc88d1acea165109e44"
	// DEGEN taxes 1% out of the pool (buy) and 3% into it (sell).
	degenTaxed = `{"token":"` + aeroDEGEN + `","buyTax":"100","sellTax":"300","pv":2}`
)

// taxedAeroPool is the Aerodrome WETH/DEGEN fixture with taxInfo (JSON, "" for none) in its Extra.
func taxedAeroPool(t *testing.T, taxInfo string) *PoolSimulator {
	t.Helper()
	p := poolEntity
	if taxInfo != "" {
		p.Extra = strings.TrimSuffix(p.Extra, "}") + `,"tT":` + taxInfo + `}`
	}
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	return sim
}

func less(amount *big.Int, bps int64) *big.Int { // amount - floor(amount*bps/10000)
	tax := new(big.Int).Div(new(big.Int).Mul(amount, big.NewInt(bps)), big.NewInt(10000))
	return new(big.Int).Sub(amount, tax)
}

func aeroQuote(t *testing.T, sim *PoolSimulator, tokenIn string, amountIn *big.Int, tokenOut string) *testutil.CalcAmountOutResult {
	t.Helper()
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amountIn}, TokenOut: tokenOut})
	require.NoError(t, err)
	return res
}

// A sell-taxed input swaps what the pool is paid; a buy-taxed output reaches the swapper less its
// tax. SwapInfo carries the pool-side amounts.
func TestTaxedAeroPool(t *testing.T) {
	t.Parallel()
	taxed, untaxed := taxedAeroPool(t, degenTaxed), taxedAeroPool(t, "")

	sellIn := big.NewInt(1e18)
	got := aeroQuote(t, taxed, aeroDEGEN, sellIn, aeroWETH)
	want := aeroQuote(t, untaxed, aeroDEGEN, less(sellIn, 300), aeroWETH)
	assert.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
	assert.Equal(t, want.Fee.Amount, got.Fee.Amount, "the pool's fee is on what it is paid")
	assert.Equal(t, SwapInfo{Fee: *uint256.MustFromBig(want.Fee.Amount), EffectiveAmountIn: uint256.MustFromBig(less(sellIn, 300)), GrossAmountOut: uint256.MustFromBig(want.TokenAmountOut.Amount)}, got.SwapInfo)

	buyIn := big.NewInt(1e16)
	got = aeroQuote(t, taxed, aeroWETH, buyIn, aeroDEGEN)
	wantBuy := aeroQuote(t, untaxed, aeroWETH, buyIn, aeroDEGEN)
	gross := wantBuy.TokenAmountOut.Amount
	assert.Equal(t, less(gross, 100), got.TokenAmountOut.Amount)
	assert.Equal(t, SwapInfo{Fee: *uint256.MustFromBig(wantBuy.Fee.Amount), EffectiveAmountIn: uint256.MustFromBig(buyIn), GrossAmountOut: uint256.MustFromBig(gross)}, got.SwapInfo)

	plain := aeroQuote(t, untaxed, aeroDEGEN, sellIn, aeroWETH)
	assert.Equal(t, SwapInfo{Fee: *uint256.MustFromBig(plain.Fee.Amount)}, plain.SwapInfo, "an untaxed swap carries its fee in SwapInfo")
}

// Exact-out inverts exact-in with the tax on either side.
func TestTaxedAeroPool_CalcAmountIn(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: taxedAeroPool(t, degenTaxed)})
}

// The pool moves by what it was paid and paid out, as an untaxed pool swapping those amounts does.
func TestTaxedAeroPool_UpdateBalance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tokenIn, tokenOut  string
		amountIn, credited *big.Int
	}{
		{aeroDEGEN, aeroWETH, big.NewInt(1e18), less(big.NewInt(1e18), 300)},
		{aeroWETH, aeroDEGEN, big.NewInt(1e16), big.NewInt(1e16)},
	} {
		taxed, untaxed := taxedAeroPool(t, degenTaxed), taxedAeroPool(t, "")
		got := aeroQuote(t, taxed, tc.tokenIn, tc.amountIn, tc.tokenOut)
		taxed.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: tc.amountIn},
			TokenAmountOut: *got.TokenAmountOut, Fee: *got.Fee, SwapInfo: got.SwapInfo})
		want := aeroQuote(t, untaxed, tc.tokenIn, tc.credited, tc.tokenOut)
		untaxed.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: tc.credited},
			TokenAmountOut: *want.TokenAmountOut, Fee: *want.Fee, SwapInfo: want.SwapInfo})
		assert.Equal(t, untaxed.Info.Reserves, taxed.Info.Reserves, tc.tokenIn)
	}
}

// The tracker hands tokentax.Track the pool itself as a V2 venue with both tokens, off by default,
// and keeps the stored tax under overrides; the TaxInfo it returns reaches the Extra.
func TestTrackTokenTax(t *testing.T) {
	t.Parallel()
	const now = 1_000_000
	p := entity.Pool{Address: "0x9e4cb8b916289864321661ce02cf66aa5ba63c94", Extra: `{}`,
		Tokens: []*entity.PoolToken{{Address: aeroWETH}, {Address: aeroDEGEN}}}
	stub := tokentaxtest.NewNode(t, tokentax.ProbeContract, 8453, 100, tokentaxtest.Answer(t, tokentax.ProbeContract,
		tokentaxtest.Probed(0, 0, 0), tokentaxtest.Probed(0, 100, 300)), nil)

	off := &PoolTracker{config: &Config{}, ethrpcClient: stub.Client()}
	assert.Nil(t, off.trackTokenTax(t.Context(), p, big.NewInt(9), false, now))
	assert.Zero(t, stub.Calls.Load(), "off by default")

	on := &PoolTracker{config: &Config{TokenTax: tokentax.Config{Enabled: lo.ToPtr(true)}}, ethrpcClient: stub.Client()}
	info := on.trackTokenTax(t.Context(), p, big.NewInt(9), false, now)
	require.NotNil(t, info)
	assert.Equal(t, aeroDEGEN, info.Token)
	assert.Equal(t, uint256.NewInt(300), info.SellTaxBps)
	assert.Equal(t, uint8(tokentax.VenueV2Pair), stub.Args[0])
	assert.Equal(t, common.HexToAddress(p.Address), stub.Args[1])
	assert.Equal(t, []common.Address{common.HexToAddress(aeroWETH), common.HexToAddress(aeroDEGEN)}, stub.Args[2])

	due := *info
	due.NextCheckAt = now // due a check: only the overrides keep the probe off
	stored, err := json.Marshal(PoolExtra{TaxInfo: &due})
	require.NoError(t, err)
	p.Extra = string(stored)
	assert.Equal(t, &due, on.trackTokenTax(t.Context(), p, big.NewInt(9), true, now), "overrides keep it")
	assert.EqualValues(t, 1, stub.Calls.Load())

	updated, err := on.updatePool(p, ReserveData{Reserve0: uint256.NewInt(1), Reserve1: uint256.NewInt(2)}, false, 30, info, 10)
	require.NoError(t, err)
	var extra PoolExtra
	require.NoError(t, json.Unmarshal([]byte(updated.Extra), &extra))
	assert.Equal(t, info, extra.TaxInfo)
}

// The dex's properties decode into Config as a config loader gives them (lowercased keys, durations as
// strings).
func TestConfigTokenTaxFromProperties(t *testing.T) {
	t.Parallel()
	var cfg Config
	require.NoError(t, pool.PropertiesToStruct(map[string]any{
		"tokentax": map[string]any{"enabled": true, "maxinterval": "6h"}}, &cfg))
	assert.True(t, cfg.TokenTax.On(false))
	assert.Equal(t, 6*time.Hour, cfg.TokenTax.MaxInterval.Duration)
}

// A swap whose SwapInfo carries no amounts moves the pool by the params, never panics.
func TestUpdateBalanceEmptySwapInfo(t *testing.T) {
	t.Parallel()
	sim := taxedAeroPool(t, "")
	res := aeroQuote(t, sim, aeroWETH, big.NewInt(1e16), aeroDEGEN)
	want := sim.CloneState().(*PoolSimulator)
	want.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: aeroWETH, Amount: big.NewInt(1e16)},
		TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee})
	sim.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: aeroWETH, Amount: big.NewInt(1e16)},
		TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: SwapInfo{}})
	assert.Equal(t, want.Info.Reserves, sim.Info.Reserves)
}

// The meta marks a swap whose output is buy-taxed, for the encoder.
func TestMetaBuyTaxed(t *testing.T) {
	t.Parallel()
	sim := taxedAeroPool(t, degenTaxed)
	assert.True(t, sim.GetMetaInfo(aeroWETH, aeroDEGEN).(PoolMeta).BuyTaxed)
	assert.False(t, sim.GetMetaInfo(aeroDEGEN, aeroWETH).(PoolMeta).BuyTaxed)
}

// A refresh reading a block older than the pool's keeps the pool, and probes nothing: the probe
// runs only for a refresh that is stored.
func TestGetNewPoolState_StaleReadProbesNothing(t *testing.T) {
	t.Parallel()
	const head = 100
	responder := testutil.NewMethodResponder(t, poolFactoryABI, poolABI).
		Set(poolFactoryMethodIsPaused, false).
		Set(poolFactoryMethodGetFee, big.NewInt(30)).
		Set(poolMethodGetReserves, big.NewInt(1000), big.NewInt(2000), big.NewInt(0))
	stub := tokentaxtest.NewNode(t, tokentax.ProbeContract, 8453, head, tokentaxtest.Answer(t, tokentax.ProbeContract,
		tokentaxtest.Probed(0, 0, 0), tokentaxtest.Probed(0, 100, 300)),
		func(c testutil.NodeCall) ([]byte, error) {
			ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 0, responder.Respond)
			if err != nil {
				return nil, testutil.Revert(nil)
			}
			return ret, nil
		})
	tracker, err := NewPoolTracker(&Config{FactoryAddress: "0x420dd381b31aef6683db6b902084cb0ffece40da",
		TokenTax: tokentax.Config{Enabled: lo.ToPtr(true)}}, stub.Client())
	require.NoError(t, err)
	p := entity.Pool{Address: "0x9e4cb8b916289864321661ce02cf66aa5ba63c94", Extra: `{}`, StaticExtra: `{"stable":false}`,
		Tokens: []*entity.PoolToken{{Address: aeroWETH}, {Address: aeroDEGEN}}}

	p.BlockNumber = head + 1
	got, err := tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.Equal(t, p, got, "kept as it is")
	assert.Zero(t, stub.Calls.Load())

	p.BlockNumber = head - 1
	got, err = tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, stub.Calls.Load())
	assert.Equal(t, uint64(head), got.BlockNumber)
	var extra PoolExtra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	require.NotNil(t, extra.TaxInfo)
	assert.Equal(t, aeroDEGEN, extra.TaxInfo.Token)
}

// A refresh with state overrides (a pending transaction's prestate) probes nothing and keeps the
// stored tax: the probe would run against the chain without them.
func TestGetNewPoolStateWithOverrides_ProbesNothing(t *testing.T) {
	t.Parallel()
	const head = 100
	responder := testutil.NewMethodResponder(t, poolFactoryABI, poolABI).
		Set(poolFactoryMethodIsPaused, false).
		Set(poolFactoryMethodGetFee, big.NewInt(30)).
		Set(poolMethodGetReserves, big.NewInt(1000), big.NewInt(2000), big.NewInt(0))
	stub := tokentaxtest.NewNode(t, tokentax.ProbeContract, 8453, head, tokentaxtest.Answer(t, tokentax.ProbeContract,
		tokentaxtest.Probed(0, 0, 0), tokentaxtest.Probed(0, 100, 300)),
		func(c testutil.NodeCall) ([]byte, error) {
			ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 0, responder.Respond)
			if err != nil {
				return nil, testutil.Revert(nil)
			}
			return ret, nil
		})
	tracker, err := NewPoolTracker(&Config{FactoryAddress: "0x420dd381b31aef6683db6b902084cb0ffece40da",
		TokenTax: tokentax.Config{Enabled: lo.ToPtr(true)}}, stub.Client())
	require.NoError(t, err)
	p := entity.Pool{Address: "0x9e4cb8b916289864321661ce02cf66aa5ba63c94", Extra: `{}`, StaticExtra: `{"stable":false}`,
		Tokens: []*entity.PoolToken{{Address: aeroWETH}, {Address: aeroDEGEN}}}

	got, err := tracker.GetNewPoolStateWithOverrides(t.Context(), p, pool.GetNewPoolStateWithOverridesParams{
		Overrides: map[common.Address]gethclient.OverrideAccount{common.HexToAddress(aeroDEGEN): {}}})
	require.NoError(t, err)
	assert.Zero(t, stub.Calls.Load(), "not probed")
	var extra PoolExtra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	assert.Nil(t, extra.TaxInfo)
}

func TestNewPoolTracker_RejectsAMalformedQuoteSource(t *testing.T) {
	t.Parallel()
	_, err := NewPoolTracker(&Config{TokenTax: tokentax.Config{QuoteSource: "0x1234"}}, nil)
	assert.Error(t, err)
}
