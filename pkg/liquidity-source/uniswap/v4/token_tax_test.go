package uniswapv4

import (
	"context"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	graphqlpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/graphql"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax/tokentaxtest"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// storedTaxInfo is the TaxInfo in the pool's Extra, nil if none.
func storedTaxInfo(p *entity.Pool) *tokentax.TaxInfo {
	var extra struct {
		TaxInfo *tokentax.TaxInfo `json:"tT"`
	}
	_ = json.Unmarshal([]byte(p.Extra), &extra)
	return extra.TaxInfo
}

type probedTax = tokentaxtest.Tax

var probed = tokentaxtest.Probed

func newProbeTracker(t *testing.T, cfg Config, answer func() ([]byte, error)) (*PoolTracker, *tokentaxtest.Node) {
	t.Helper()
	node := tokentaxtest.NewNode(t, tokentax.ProbeContract, 1, 100, answer, nil)
	if cfg.ChainID == 0 {
		cfg.ChainID = valueobject.ChainIDEthereum
	}
	tracker, err := NewPoolTracker(&cfg, node.Client(), nil)
	require.NoError(t, err)
	return tracker, node
}

// The token tax config is checked when the tracker is built, as uniswap-v2's and velodrome-v2's.
func TestNewPoolTracker_ValidatesTokenTax(t *testing.T) {
	t.Parallel()
	for _, tt := range []tokentax.Config{{QuoteSource: "poolmanager"}, {ProbeOrigin: "wallet"}} {
		_, err := NewPoolTracker(&Config{TokenTax: tt}, nil, nil)
		assert.Error(t, err)
	}
	_, err := NewPoolTracker(&Config{TokenTax: tokentax.Config{ProbeOrigin: "0x00000000000000000000000000000000000000f1"}}, nil, nil)
	assert.NoError(t, err)
}

func probeAnswer(t *testing.T, taxes ...probedTax) func() ([]byte, error) {
	return tokentaxtest.Answer(t, tokentax.ProbeContract, taxes...)
}

const (
	taxedToken = "0x62359ed7505efc61ff1d56fef82158ccaffa23d7"
	otherToken = "0x00f04529c0022d4b8223dcd6d14907594cc02453"
)

func taxTrackedPool(extra string, native bool) (*entity.Pool, StaticExtra) {
	p := &entity.Pool{Address: "0xpool", Extra: extra,
		Tokens: []*entity.PoolToken{{Address: otherToken}, {Address: taxedToken}}}
	return p, StaticExtra{IsNative: [2]bool{native, false}}
}

// scheduledTax is info as Track stores it, due again at at after waiting interval.
func scheduledTax(info tokentax.TaxInfo, at, interval int64) *tokentax.TaxInfo { // the current probe's
	info.NextCheckAt, info.CheckInterval, info.ProbeVersion = at, interval, tokentax.CurrentProbeVersion
	return &info
}

// trackTokenTax hands tokentax.Track the pool as a V4 venue: its ERC-20 tokens, measured against the
// PoolManager its swaps settle with.
func TestTrackTokenTax(t *testing.T) {
	t.Parallel()
	block := big.NewInt(100)
	const now, hour = 1_000_000, tokentax.MinCheckInterval
	on := Config{TokenTax: tokentax.Config{Enabled: lo.ToPtr(true)}}

	t.Run("the pool's tokens against the PoolManager, at the block", func(t *testing.T) {
		tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)))
		p, se := taxTrackedPool(`{}`, false)
		got := tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now})
		assert.Equal(t, scheduledTax(tokentax.TaxInfo{Token: taxedToken, BuyTaxBps: uint256.NewInt(100),
			SellTaxBps: uint256.NewInt(100), Block: 100}, now+hour, hour), got)
		require.Len(t, node.Args, 5)
		assert.Equal(t, uint8(tokentax.VenueV4PoolManager), node.Args[0])
		assert.Equal(t, common.Address{}, node.Args[4], "a PoolManager is never bought through")
		assert.Equal(t, PoolManager[valueobject.ChainIDEthereum], node.Args[1])
		assert.Equal(t, []common.Address{common.HexToAddress(otherToken), common.HexToAddress(taxedToken)}, node.Args[2])
	})

	t.Run("a native currency is not probed", func(t *testing.T) {
		tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0)))
		p, se := taxTrackedPool(`{}`, true)
		tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now})
		assert.Equal(t, []common.Address{common.HexToAddress(taxedToken)}, node.Args[2])
	})

	t.Run("a fork's own PoolManager", func(t *testing.T) {
		tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		p, se := taxTrackedPool(`{}`, false)
		own := common.HexToAddress("0x1234")
		se.PoolManager = &own
		tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now})
		assert.Equal(t, own, node.Args[1])
	})

	t.Run("a hook the executor runs another way is never taxed", func(t *testing.T) {
		for _, exchange := range []string{valueobject.ExchangeUniswapV4HyFiProp, valueobject.ExchangeUniswapV4Angstrom} {
			tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)))
			p, se := taxTrackedPool(`{}`, false)
			p.Exchange = exchange
			assert.Nil(t, tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now}), exchange)
			assert.Zero(t, node.Calls.Load(), exchange)
		}
	})

	t.Run("those hooks of a fork too; Angstrom L2 runs the V4 batch, so is taxed", func(t *testing.T) {
		for exchange, probedWant := range map[string]bool{
			ForkExchange(valueobject.ExchangeUniswapV4HyFiProp, "elyspump-v4"): false,
			ForkExchange(valueobject.ExchangeUniswapV4Angstrom, "elyspump-v4"): false,
			valueobject.ExchangeUniswapV4AngstromL2:                            true,
		} {
			tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)))
			p, se := taxTrackedPool(`{}`, false)
			p.Exchange = exchange
			tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now})
			assert.Equal(t, probedWant, node.Calls.Load() == 1, exchange)
		}
	})

	t.Run("an older record without its own PoolManager: the one its swaps are sent to", func(t *testing.T) {
		cfg := on
		cfg.PoolManagerAddress = "0x0000000000000000000000000000000000005678" // listed pools carry it
		tracker, node := newProbeTracker(t, cfg, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		p, se := taxTrackedPool(`{}`, false)
		se.PoolManager = nil
		tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now})
		assert.Equal(t, PoolManager[valueobject.ChainIDEthereum], node.Args[1])
	})

	t.Run("off by default: no probe, no tax", func(t *testing.T) {
		tracker, node := newProbeTracker(t, Config{}, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		p, se := taxTrackedPool(taxExtra(scheduledTax(tokentax.TaxInfo{}, now, hour)), false)
		assert.Nil(t, tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now}))
		assert.Zero(t, node.Calls.Load())
	})

	t.Run("overrides keep the stored tax, due or not", func(t *testing.T) {
		tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		stored := scheduledTax(tokentax.TaxInfo{}, now, hour)
		p, se := taxTrackedPool(taxExtra(stored), false)
		assert.Equal(t, stored, tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: true, now: now}))
		assert.Zero(t, node.Calls.Load())
	})

	t.Run("the stored tax is what Track is given", func(t *testing.T) {
		tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		stored := scheduledTax(tokentax.TaxInfo{}, now+1, hour)
		p, se := taxTrackedPool(taxExtra(stored), false)
		assert.Equal(t, stored, tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now}), "not due")
		assert.Zero(t, node.Calls.Load())
	})
}

func taxExtra(info *tokentax.TaxInfo) string {
	raw, _ := json.Marshal(map[string]any{"tT": info})
	return string(raw)
}

func TestTaxStateReachesExtra(t *testing.T) {
	t.Parallel()
	info := scheduledTax(tokentax.TaxInfo{Token: taxedToken, BuyTaxBps: uint256.NewInt(100),
		SellTaxBps: uint256.NewInt(300)}, 42, 3600)
	res := FetchRPCResult{Liquidity: uint256.NewInt(1), Slot0: Slot0Data{SqrtPriceX96: uint256.NewInt(1), Tick: new(int32)},
		TaxInfo: info}
	extra, err := json.Marshal(res.ToExtra(nil))
	require.NoError(t, err)

	assert.Equal(t, info, storedTaxInfo(&entity.Pool{Extra: string(extra)}))

	var simExtra ExtraU256
	require.NoError(t, json.Unmarshal(extra, &simExtra))
	assert.Equal(t, info, simExtra.TaxInfo)
}

// TestTokenTax_Refresh: a refresh runs the probe at the tracker's clock when due and stores the
// outcome, with its schedule, in the pool's Extra. The stub node answers every eth_call with the
// state multicall's result, so the probe (which must revert) fails: the refresh still succeeds.
func TestTokenTax_Refresh(t *testing.T) {
	block := new(atomic.Uint64)
	block.Store(777)
	tr := newStateBlockTracker(t, block)
	tr.config.TokenTax, tr.config.ChainID = tokentax.Config{Enabled: lo.ToPtr(true)}, valueobject.ChainIDEthereum
	const hour = tokentax.MinCheckInterval

	p := schedulePool(t, plainHookAddr, 0)
	p.Tokens = []*entity.PoolToken{{Address: otherToken}, {Address: taxedToken}}
	got := tr.refresh(t, p, 5_000, `{"a":1}`, nil, nil, nil)
	unanswered := &tokentax.TaxInfo{NextCheckAt: 5_000 + hour, CheckInterval: hour} // no probe's rates
	assert.Equal(t, unanswered, storedTaxInfo(&got), "no answer yet")

	again := tr.refresh(t, got, 6_000, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, unanswered, storedTaxInfo(&again), "not due: unprobed")

	var extra map[string]json.RawMessage
	err := json.Unmarshal([]byte(got.Extra), &extra)
	require.NoError(t, err)
	extra["tT"], err = json.Marshal(scheduledTax(tokentax.TaxInfo{}, 6_500, hour))
	require.NoError(t, err)
	raw, err := json.Marshal(extra)
	require.NoError(t, err)
	got.Extra = string(raw)
	known := tr.refresh(t, got, 7_000, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, scheduledTax(tokentax.TaxInfo{}, 7_000+2*hour, 2*hour), storedTaxInfo(&known),
		"due, failed: the known answer stays and the wait doubles")
}

// The dex's properties decode into Config as a config loader gives them (lowercased keys, durations as
// strings).
func TestConfigTokenTaxFromProperties(t *testing.T) {
	t.Parallel()
	var cfg Config
	require.NoError(t, pool.PropertiesToStruct(map[string]any{
		"tokentax": map[string]any{"enabled": true, "mininterval": "10m"}}, &cfg))
	assert.True(t, cfg.TokenTax.On(false))
	assert.Equal(t, 10*time.Minute, cfg.TokenTax.MinInterval.Duration)
}

// hyFiLikeHookAddr is a hook the executor runs another way (its exchange is HyFi's), for a pool
// listed before the hook was known: its stored exchange is still plain uniswap-v4.
var hyFiLikeHookAddr = common.HexToAddress("0x00000000000000000000000000000000000d0041")

var _ = RegisterHooks(&plainHook{&BaseHook{Exchange: valueobject.ExchangeUniswapV4HyFiProp}}, hyFiLikeHookAddr)

// A refresh whose probe answers stores the tax in the pool's Extra, and keeps it until it is due; a
// pool whose hook the executor runs another way is not probed. The probe (a deployless call, no "to")
// goes to a node that answers it, every other call to the state stub.
func TestTokenTax_RefreshMeasured(t *testing.T) {
	block := new(atomic.Uint64)
	block.Store(777)
	state := aggregateAnswer(t, block)
	node := tokentaxtest.NewNode(t, tokentax.ProbeContract, 1, 777, probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)),
		func(testutil.NodeCall) ([]byte, error) { return state(), nil })
	probeCalls := &node.Calls
	gql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"ticks":[]}}`))
	}))
	t.Cleanup(gql.Close)
	orig := NowFn
	t.Cleanup(func() { NowFn = orig; testHX = `{"a":1}`; testReserves = nil })
	tr := &PoolTracker{config: &Config{ChainID: valueobject.ChainIDEthereum,
		TokenTax: tokentax.Config{Enabled: lo.ToPtr(true)}},
		ethrpcClient: node.Client(), graphqlClient: graphqlpkg.NewClient(gql.URL)}

	p := schedulePool(t, plainHookAddr, 0)
	p.Exchange = valueobject.ExchangeUniswapV4
	p.Tokens = []*entity.PoolToken{{Address: otherToken, Decimals: 18}, {Address: taxedToken, Decimals: 18}}
	const now, hour = 5_000, tokentax.MinCheckInterval

	// A refresh with state overrides (a pending transaction's prestate) probes nothing: the probe would
	// run against the chain without them.
	NowFn = func() int64 { return now }
	overridden, oErr := tr.GetNewPoolStateWithOverrides(t.Context(), p, pool.GetNewPoolStateWithOverridesParams{
		Overrides: map[common.Address]gethclient.OverrideAccount{common.HexToAddress(taxedToken): {}}})
	require.NoError(t, oErr)
	assert.Nil(t, storedTaxInfo(&overridden))
	require.Zero(t, probeCalls.Load(), "not probed")

	got := tr.refresh(t, p, now, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, scheduledTax(tokentax.TaxInfo{Token: taxedToken, BuyTaxBps: uint256.NewInt(100),
		SellTaxBps: uint256.NewInt(100), Block: 777}, now+hour, hour), storedTaxInfo(&got))

	again := tr.refresh(t, got, now+60, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, storedTaxInfo(&got), storedTaxInfo(&again), "not due: kept, unprobed")
	require.EqualValues(t, 1, probeCalls.Load())

	// The hook's exchange decides, not the stored one this refresh replaces.
	hyFi := schedulePool(t, hyFiLikeHookAddr, 0)
	hyFi.Exchange = valueobject.ExchangeUniswapV4
	hyFi.Tokens = p.Tokens
	gotHyFi := tr.refresh(t, hyFi, now, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, valueobject.ExchangeUniswapV4HyFiProp, gotHyFi.Exchange)
	assert.Nil(t, storedTaxInfo(&gotHyFi))
	assert.EqualValues(t, 1, probeCalls.Load(), "not probed")

	// A read behind the block the tax was measured at (a lagging node) keeps it, due or not, unprobed,
	// however many such reads come in a row and whatever they write of the pool's own state.
	require.Contains(t, got.Extra, `"b":777`)
	measuredLater := got
	measuredLater.Extra = strings.Replace(got.Extra, `"b":777`, `"b":778`, 1)
	behind := tr.refresh(t, measuredLater, now+2*hour, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, storedTaxInfo(&measuredLater), storedTaxInfo(&behind))
	behindAgain := tr.refresh(t, behind, now+3*hour, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, storedTaxInfo(&measuredLater), storedTaxInfo(&behindAgain))
	assert.EqualValues(t, 1, probeCalls.Load(), "not probed")

	// A read behind the pool's last state read, though ahead of the tax's block, keeps the tax and
	// raises its block to that read's; a second such read, after the first wrote its older sB, is
	// behind the raised block.
	require.Contains(t, behindAgain.Extra, `"sB":777`)
	seenLater := behindAgain
	seenLater.Extra = strings.Replace(strings.Replace(behindAgain.Extra, `"b":778`, `"b":770`, 1),
		`"sB":777`, `"sB":780`, 1)
	kept := tr.refresh(t, seenLater, now+3*hour, `{"a":1}`, nil, nil, nil)
	require.Contains(t, kept.Extra, `"sB":777`, "the tracker keeps its stale-read policy")
	assert.EqualValues(t, 780, storedTaxInfo(&kept).Block)
	keptAgain := tr.refresh(t, kept, now+3*hour, `{"a":1}`, nil, nil, nil)
	assert.EqualValues(t, 780, storedTaxInfo(&keptAgain).Block)
	assert.Equal(t, storedTaxInfo(&seenLater).BuyTaxBps, storedTaxInfo(&keptAgain).BuyTaxBps)
	assert.EqualValues(t, 1, probeCalls.Load(), "not probed")
	behindAgain = keptAgain

	// A read at a later block, due, measures again and stamps that block.
	block.Store(781)
	ahead := tr.refresh(t, behindAgain, now+3*hour, `{"a":1}`, nil, nil, nil)
	assert.EqualValues(t, 2, probeCalls.Load())
	assert.EqualValues(t, 781, storedTaxInfo(&ahead).Block)
	assert.Equal(t, 2*hour, storedTaxInfo(&ahead).CheckInterval, "the same tax: the wait doubles")

	// Due again, read at 781, with this refresh's log at 790: a read behind what this refresh logged
	// keeps the tax, raised to 790.
	due := storedTaxInfo(&ahead).NextCheckAt
	logged := tr.refresh(t, ahead, due, `{"a":1}`, nil,
		[]ethtypes.Log{{Address: common.HexToAddress("0x1"), BlockNumber: 790}}, nil)
	assert.EqualValues(t, 2, probeCalls.Load(), "not probed")
	assert.EqualValues(t, 790, storedTaxInfo(&logged).Block)
	assert.Equal(t, storedTaxInfo(&ahead).NextCheckAt, storedTaxInfo(&logged).NextCheckAt, "still due")

	// Behind the block a lens read of the pool is due at, too.
	block.Store(795)
	require.Contains(t, logged.Extra, `"sB":`)
	lensDue := logged
	lensDue.Extra = strings.Replace(logged.Extra, `"sB":`, `"lensDue":800,"sB":`, 1)
	keptForLens := tr.refresh(t, lensDue, due, `{"a":1}`, nil, nil, nil)
	assert.EqualValues(t, 2, probeCalls.Load(), "not probed")
	assert.EqualValues(t, 800, storedTaxInfo(&keptForLens).Block)

	// A refresh that fails after its state read (its hook's) spends no probe.
	block.Store(801)
	failing := keptForLens
	failing.StaticExtra = strings.Replace(failing.StaticExtra, plainHookAddr.Hex(), failingHookAddr.Hex(), 1)
	require.NotEqual(t, keptForLens.StaticExtra, failing.StaticExtra)
	NowFn = func() int64 { return due }
	_, err := tr.GetNewPoolState(t.Context(), failing, pool.GetNewPoolStateParams{})
	require.Error(t, err)
	assert.EqualValues(t, 2, probeCalls.Load(), "not probed")

	// The same refresh, its hook working: probed once, at 801.
	measured := tr.refresh(t, keptForLens, due, `{"a":1}`, nil, nil, nil)
	assert.EqualValues(t, 3, probeCalls.Load())
	assert.EqualValues(t, 801, storedTaxInfo(&measured).Block)

	// Due again, read at 805, with this refresh's logs newest first (820, 810): kept, raised to 820.
	due = storedTaxInfo(&measured).NextCheckAt
	block.Store(805)
	descending := tr.refresh(t, measured, due, `{"a":1}`, nil, []ethtypes.Log{
		{Address: common.HexToAddress("0x1"), BlockNumber: 820}, {Address: common.HexToAddress("0x1"), BlockNumber: 810}}, nil)
	assert.EqualValues(t, 3, probeCalls.Load(), "not probed")
	assert.EqualValues(t, 820, storedTaxInfo(&descending).Block)

	// A read behind the pool's own block (its tick cursor), ahead of every other mark: kept.
	block.Store(830)
	cursorAhead := descending
	cursorAhead.BlockNumber = 900
	keptByCursor := tr.refresh(t, cursorAhead, due, `{"a":1}`, nil, nil, nil)
	assert.EqualValues(t, 3, probeCalls.Load(), "not probed")
	assert.EqualValues(t, 900, storedTaxInfo(&keptByCursor).Block)

	// A bootstrap probes once its state is accepted, and not at all when its hook fails.
	block.Store(950)
	NowFn = func() int64 { return due }
	fresh := schedulePool(t, plainHookAddr, 0)
	fresh.Tokens = p.Tokens
	booted, err := tr.BootstrapPoolState(t.Context(), fresh, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	assert.EqualValues(t, 4, probeCalls.Load())
	assert.EqualValues(t, 950, storedTaxInfo(&booted).Block)
	freshFailing := fresh
	freshFailing.StaticExtra = strings.Replace(fresh.StaticExtra, plainHookAddr.Hex(), failingHookAddr.Hex(), 1)
	_, err = tr.BootstrapPoolState(t.Context(), freshFailing, pool.GetNewPoolStateParams{})
	require.Error(t, err)
	assert.EqualValues(t, 4, probeCalls.Load(), "not probed")
}

// The taxed amounts in SwapInfo are the simulator's own, never in its JSON.
func TestSwapInfo_TaxedAmountsHidden(t *testing.T) {
	t.Parallel()
	info := SwapInfo{Taxed: tokentax.Taxed{EffectiveAmountIn: uint256.NewInt(1), GrossAmountOut: uint256.NewInt(2)}}
	encoded, err := json.Marshal(info)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "Amount")
}

// failingHook is a hook whose Track fails, at failingHookAddr.
type failingHook struct{ plainHook }

func (*failingHook) Track(context.Context, *HookParam) (json.RawMessage, error) {
	return nil, errors.New("hook state unreadable")
}

var failingHookAddr = common.HexToAddress("0x00000000000000000000000000000000000d0042")

var _ = RegisterHooks(&failingHook{plainHook{&BaseHook{}}}, failingHookAddr)
