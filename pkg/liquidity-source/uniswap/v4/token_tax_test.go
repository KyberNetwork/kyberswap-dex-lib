package uniswapv4

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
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

type probedTax = struct {
	Status  uint8
	BuyBps  *big.Int
	SellBps *big.Int
}

func probed(status uint8, buy, sell int64) probedTax {
	return probedTax{Status: status, BuyBps: big.NewInt(buy), SellBps: big.NewInt(sell)}
}

// probeNode is a node whose deployless calls are TokenTaxProbe runs answered by answer, counting
// them and recording the arguments of the last.
type probeNode struct {
	calls atomic.Int32
	args  []any
}

func newProbeTracker(t *testing.T, cfg Config, answer func() ([]byte, error)) (*PoolTracker, *probeNode) {
	t.Helper()
	n := &probeNode{}
	stub := testutil.NewNodeStub(t, 1, 100, func(c testutil.NodeCall) ([]byte, error) {
		require.Nil(t, c.To, "only the probe is called")
		args, err := tokentax.ProbeContract.UnpackArgs(c.Data)
		require.NoError(t, err)
		n.args = args
		n.calls.Add(1)
		return answer()
	})
	if cfg.ChainID == 0 {
		cfg.ChainID = valueobject.ChainIDEthereum
	}
	return NewPoolTracker(&cfg, stub.Client(), nil), n
}

func probeAnswer(t *testing.T, taxes ...probedTax) func() ([]byte, error) {
	return func() ([]byte, error) {
		payload, err := tokentax.ProbeContract.PackResult(taxes)
		require.NoError(t, err)
		return nil, testutil.Revert(payload)
	}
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
func scheduledTax(info tokentax.TaxInfo, at, interval int64) *tokentax.TaxInfo {
	info.TaxCheckVersion, info.NextCheckAt, info.CheckInterval = tokentax.CheckVersion, at, interval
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
			SellTaxBps: uint256.NewInt(100), Checked: true, Block: 100}, now+hour, hour), got)
		require.Len(t, node.args, 5)
		assert.Equal(t, uint8(tokentax.VenueV4PoolManager), node.args[0])
		assert.Equal(t, common.Address{}, node.args[4], "a PoolManager is never bought through")
		assert.Equal(t, PoolManager[valueobject.ChainIDEthereum], node.args[1])
		assert.Equal(t, []common.Address{common.HexToAddress(otherToken), common.HexToAddress(taxedToken)}, node.args[2])
	})

	t.Run("a native currency is not probed", func(t *testing.T) {
		tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0)))
		p, se := taxTrackedPool(`{}`, true)
		tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now})
		assert.Equal(t, []common.Address{common.HexToAddress(taxedToken)}, node.args[2])
	})

	t.Run("a fork's own PoolManager", func(t *testing.T) {
		tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		p, se := taxTrackedPool(`{}`, false)
		own := common.HexToAddress("0x1234")
		se.PoolManager = &own
		tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now})
		assert.Equal(t, own, node.args[1])
	})

	t.Run("a hook the executor runs another way is never taxed", func(t *testing.T) {
		for _, exchange := range []string{valueobject.ExchangeUniswapV4HyFiProp, valueobject.ExchangeUniswapV4Angstrom} {
			tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)))
			p, se := taxTrackedPool(`{}`, false)
			p.Exchange = exchange
			assert.Nil(t, tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now}), exchange)
			assert.Zero(t, node.calls.Load(), exchange)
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
			assert.Equal(t, probedWant, node.calls.Load() == 1, exchange)
		}
	})

	t.Run("an older record without its own PoolManager: the one its swaps are sent to", func(t *testing.T) {
		cfg := on
		cfg.PoolManagerAddress = "0x0000000000000000000000000000000000005678" // listed pools carry it
		tracker, node := newProbeTracker(t, cfg, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		p, se := taxTrackedPool(`{}`, false)
		se.PoolManager = nil
		tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now})
		assert.Equal(t, PoolManager[valueobject.ChainIDEthereum], node.args[1])
	})

	t.Run("off by default: no probe, no tax", func(t *testing.T) {
		tracker, node := newProbeTracker(t, Config{}, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		p, se := taxTrackedPool(taxExtra(scheduledTax(tokentax.TaxInfo{Checked: true}, now, hour)), false)
		assert.Nil(t, tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now}))
		assert.Zero(t, node.calls.Load())
	})

	t.Run("overrides keep the stored tax, due or not", func(t *testing.T) {
		tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		stored := scheduledTax(tokentax.TaxInfo{Checked: true}, now, hour)
		p, se := taxTrackedPool(taxExtra(stored), false)
		assert.Equal(t, stored, tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: true, now: now}))
		assert.Zero(t, node.calls.Load())
	})

	t.Run("the stored tax is what Track is given", func(t *testing.T) {
		tracker, node := newProbeTracker(t, on, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
		stored := scheduledTax(tokentax.TaxInfo{Checked: true}, now+1, hour)
		p, se := taxTrackedPool(taxExtra(stored), false)
		assert.Equal(t, stored, tracker.trackTokenTax(t.Context(), p, p.Exchange, se, taxRequest{stored: storedTaxInfo(p), block: block, overrides: false, now: now}), "not due")
		assert.Zero(t, node.calls.Load())
	})
}

func taxExtra(info *tokentax.TaxInfo) string {
	raw, _ := json.Marshal(map[string]any{"tT": info})
	return string(raw)
}

func TestTaxStateReachesExtra(t *testing.T) {
	t.Parallel()
	info := scheduledTax(tokentax.TaxInfo{Token: taxedToken, BuyTaxBps: uint256.NewInt(100),
		SellTaxBps: uint256.NewInt(300), Checked: true}, 42, 3600)
	res := FetchRPCResult{Liquidity: big.NewInt(1), Slot0: Slot0Data{SqrtPriceX96: big.NewInt(1), Tick: big.NewInt(0)},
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
	assert.Equal(t, scheduledTax(tokentax.TaxInfo{}, 5_000+hour, hour), storedTaxInfo(&got), "no answer yet")

	again := tr.refresh(t, got, 6_000, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, scheduledTax(tokentax.TaxInfo{}, 5_000+hour, hour), storedTaxInfo(&again), "not due: unprobed")

	var extra map[string]json.RawMessage
	err := json.Unmarshal([]byte(got.Extra), &extra)
	require.NoError(t, err)
	extra["tT"], err = json.Marshal(scheduledTax(tokentax.TaxInfo{Checked: true}, 6_500, hour))
	require.NoError(t, err)
	raw, err := json.Marshal(extra)
	require.NoError(t, err)
	got.Extra = string(raw)
	known := tr.refresh(t, got, 7_000, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, scheduledTax(tokentax.TaxInfo{Checked: true}, 7_000+2*hour, 2*hour), storedTaxInfo(&known),
		"due, failed: the known answer stays and the wait doubles")
}

// The dex's properties decode into Config as pool-service gives them (lowercased keys, durations as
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
	var calls atomic.Int32
	state := aggregateStubAt(t, &calls, block)
	t.Cleanup(state.Close)
	var probeCalls atomic.Int32
	probes := testutil.NewNodeStub(t, 1, 777, func(c testutil.NodeCall) ([]byte, error) {
		require.Nil(t, c.To, "only the probe goes here")
		probeCalls.Add(1)
		return probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100))()
	})
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.Unmarshal(body, &req))
		url := state.URL
		var call struct {
			To *string `json:"to"`
		}
		if len(req.Params) > 0 {
			require.NoError(t, json.Unmarshal(req.Params[0], &call))
		}
		if req.Method != "eth_call" || call.To == nil {
			url = probes.URL
		}
		resp, err := http.Post(url, "application/json", bytes.NewReader(body))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(node.Close)
	gql := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"ticks":[]}}`))
	}))
	t.Cleanup(gql.Close)
	orig := NowFn
	t.Cleanup(func() { NowFn = orig; testHX = `{"a":1}`; testReserves = nil })
	tr := &PoolTracker{config: &Config{ChainID: valueobject.ChainIDEthereum,
		TokenTax: tokentax.Config{Enabled: lo.ToPtr(true)}},
		ethrpcClient: ethrpc.New(node.URL), graphqlClient: graphqlpkg.NewClient(gql.URL)}

	p := schedulePool(t, plainHookAddr, 0)
	p.Exchange = valueobject.ExchangeUniswapV4
	p.Tokens = []*entity.PoolToken{{Address: otherToken, Decimals: 18}, {Address: taxedToken, Decimals: 18}}
	const now, hour = 5_000, tokentax.MinCheckInterval
	got := tr.refresh(t, p, now, `{"a":1}`, nil, nil, nil)
	assert.Equal(t, scheduledTax(tokentax.TaxInfo{Token: taxedToken, BuyTaxBps: uint256.NewInt(100),
		SellTaxBps: uint256.NewInt(100), Checked: true, Block: 777}, now+hour, hour), storedTaxInfo(&got))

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
	require.Contains(t, got.Extra, `"block":777`)
	measuredLater := got
	measuredLater.Extra = strings.Replace(got.Extra, `"block":777`, `"block":778`, 1)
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
	seenLater.Extra = strings.Replace(strings.Replace(behindAgain.Extra, `"block":778`, `"block":770`, 1),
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

	// Due again, read at 781, with this refresh's log at 790: a read behind what this refresh logged
	// keeps the tax, raised to 790.
	due := now + 5*hour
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
}

// failingHook is a hook whose Track fails, at failingHookAddr.
type failingHook struct{ plainHook }

func (*failingHook) Track(context.Context, *HookParam) (json.RawMessage, error) {
	return nil, errors.New("hook state unreadable")
}

var failingHookAddr = common.HexToAddress("0x00000000000000000000000000000000000d0042")

var _ = RegisterHooks(&failingHook{plainHook{&BaseHook{}}}, failingHookAddr)
