package efficientprop

import (
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/titan"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestConfigValidate(t *testing.T) {
	cfg := Config{ChainID: valueobject.ChainIDBase, Fronts: []Front{{
		Address:     "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
		DoorFactory: "0x96aff8335B2Ad024557885e76338A519DE788e95",
		BaseTime:    "0x4200000000000000000000000000000000000030",
	}}}
	require.NoError(t, cfg.validate())
	assert.Equal(t, "0x0000000000aa12e24c43369a03a4b916d3cd7ced", cfg.Fronts[0].Address)
	assert.Equal(t, "0x96aff8335b2ad024557885e76338a519de788e95", cfg.Fronts[0].DoorFactory)
	assert.Equal(t, DexType, cfg.dexID())

	for name, bad := range map[string]Config{
		"no chain":   {Fronts: cfg.Fronts},
		"no fronts":  {ChainID: valueobject.ChainIDPolygon},
		"no factory": {ChainID: valueobject.ChainIDBase, Fronts: []Front{{Address: hexutil.Encode(testFactory[:])}}},
		"zero front": {ChainID: valueobject.ChainIDBase, Fronts: []Front{{
			Address: "0x0000000000000000000000000000000000000000", DoorFactory: cfg.Fronts[0].DoorFactory}}},
		"malformed": {ChainID: valueobject.ChainIDBase, Fronts: []Front{{Address: "front",
			DoorFactory: cfg.Fronts[0].DoorFactory}}},
		"front twice":      {ChainID: valueobject.ChainIDBase, Fronts: []Front{cfg.Fronts[0], cfg.Fronts[0]}},
		"malformed source": {ChainID: valueobject.ChainIDBase, Fronts: []Front{withSources(cfg.Fronts[0], "lane")}},
		"zero source": {ChainID: valueobject.ChainIDBase, Fronts: []Front{withSources(cfg.Fronts[0],
			"0x0000000000000000000000000000000000000000")}},
		"malformed implementation": {ChainID: valueobject.ChainIDBase, Fronts: []Front{withImpls(cfg.Fronts[0], "impl")}},
		"zero implementation": {ChainID: valueobject.ChainIDBase, Fronts: []Front{withImpls(cfg.Fronts[0],
			"0x0000000000000000000000000000000000000000")}},
		"malformed baseTime": {ChainID: valueobject.ChainIDBase, Fronts: []Front{withBaseTime(cfg.Fronts[0], "clock")}},
		"zero baseTime": {ChainID: valueobject.ChainIDBase, Fronts: []Front{withBaseTime(cfg.Fronts[0],
			"0x0000000000000000000000000000000000000000")}},
	} {
		assert.ErrorIs(t, bad.validate(), ErrInvalidConfig, name)
	}
}

// A dexID other than the source's own is refused, with the reason: route finding's sets know the source by that id.
func TestConfigTakesNoOtherDexID(t *testing.T) {
	for id, ok := range map[string]bool{"": true, DexType: true, "efficient-prop-base": false, "Efficient-Prop": false} {
		cfg := testConfig()
		cfg.DexID = id
		if ok {
			assert.NoError(t, cfg.validate(), "%q", id)
		} else {
			err := cfg.validate()
			assert.ErrorIs(t, err, ErrInvalidConfig, "%q", id)
			assert.ErrorContains(t, err, "one-swap", "%q", id)
		}
	}
}

// An address is held as the chain's own are written, lowercase and with its 0x, however it is configured: a front named
// with no 0x is found by its address, and one named in two spellings is named twice.
func TestConfigAddressesAreHeldInOneForm(t *testing.T) {
	const front, factory, impl = "0000000000aA12e24c43369A03A4b916D3Cd7CED", "96aff8335B2Ad024557885e76338A519DE788e95",
		"6000000000000000000000000000000000000001"
	named := func(prefix string) Front {
		return Front{Address: prefix + front, DoorFactory: prefix + factory, Implementations: []string{prefix + impl},
			ApprovedSources: []string{prefix + impl}, BaseTime: prefix + impl}
	}
	for _, prefix := range []string{"0x", "0X", ""} {
		cfg := Config{ChainID: valueobject.ChainIDBase, Fronts: []Front{named(prefix)},
			ApprovedDesks: []string{prefix + impl}}
		require.NoError(t, cfg.validate(), "%q", prefix)
		f := cfg.Fronts[0]
		assert.Equal(t, "0x"+strings.ToLower(front), f.Address, "%q", prefix)
		assert.Equal(t, "0x"+strings.ToLower(factory), f.DoorFactory, "%q", prefix)
		for _, got := range []string{f.Implementations[0], f.ApprovedSources[0], f.BaseTime, cfg.ApprovedDesks[0]} {
			assert.Equal(t, "0x"+impl, got, "%q", prefix)
		}
		twice := Config{ChainID: valueobject.ChainIDBase, Fronts: []Front{named("0x"), named(prefix)}}
		assert.ErrorIs(t, twice.validate(), ErrInvalidConfig, "0x and %q", prefix)
	}
}

// How long a fetched list of approved desks rules is at least two fetches, so one late answer lifts no desk's approval,
// and at most a day: past that a url that stopped answering would rule on, and a figure in milliseconds is refused.
func TestConfigApprovedDesksMaxAge(t *testing.T) {
	for age, ok := range map[uint64]bool{0: true, 30: true, 600: true, 86_400: true, 1: false, 29: false, 86_401: false,
		600_000: false, 1 << 63: false} {
		cfg := testConfig()
		cfg.ApprovedDesksURL, cfg.ApprovedDesksMaxAge = "https://desks.example/list", age
		if ok {
			assert.NoError(t, cfg.validate(), "%d", age)
		} else {
			assert.ErrorIs(t, cfg.validate(), ErrInvalidConfig, "%d", age)
		}
	}
}

// On a chain read at the head an allowance is under the longest a word stands, 30 s: one of that or more would quote
// nothing.
func TestConfigHeadInclusionAllowanceIsUnderAWordsLife(t *testing.T) {
	for allowance, ok := range map[uint64]bool{0: true, 1: true, 29: true, 30: false, 1000: false} {
		cfg := testConfig()
		cfg.InclusionAllowance = allowance
		if ok {
			assert.NoError(t, cfg.validate(), "%d", allowance)
		} else {
			assert.ErrorIs(t, cfg.validate(), ErrInvalidConfig, "%d", allowance)
		}
	}
}

// withBaseTime is f with its chain's millisecond-time address set to bt.
func withBaseTime(f Front, bt string) Front {
	f.BaseTime = bt
	return f
}

// A front's millisecond-time address is Base's own where unset there, none on any other chain, and lowercased where set.
func TestConfigBaseTime(t *testing.T) {
	arb := Config{ChainID: valueobject.ChainIDArbitrumOne, Fronts: []Front{withBaseTime(testConfig().Fronts[0], "")}}
	require.NoError(t, arb.validate(), "not required by the config alone")
	assert.Empty(t, arb.Fronts[0].BaseTime)
	cfg := Config{ChainID: valueobject.ChainIDBase, Fronts: []Front{withBaseTime(testConfig().Fronts[0], "")}}
	require.NoError(t, cfg.validate())
	assert.Equal(t, defaultBaseTime, cfg.Fronts[0].BaseTime)
	cfg.Fronts[0].BaseTime = "0x420000000000000000000000000000000000003A"
	require.NoError(t, cfg.validate())
	assert.Equal(t, "0x420000000000000000000000000000000000003a", cfg.Fronts[0].BaseTime)
}

func withSources(f Front, srcs ...string) Front {
	f.ApprovedSources = srcs
	return f
}

// A front's approved price sources and implementations are optional: with none named any is taken, the zero address
// never. Where any is named, those alone are. Each is a nonzero address, kept lowercased.
func TestConfigSourcesAndImplementationsAreOptional(t *testing.T) {
	one, two := common.HexToAddress("0x6000000000000000000000000000000000000abc"),
		common.HexToAddress("0x6000000000000000000000000000000000000def")
	cfg := Config{ChainID: valueobject.ChainIDBase, Fronts: []Front{{
		Address:     "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
		DoorFactory: "0x96aff8335B2Ad024557885e76338A519DE788e95",
	}}}
	require.NoError(t, cfg.validate())
	for _, takes := range []func(common.Address) bool{cfg.Fronts[0].approves, cfg.Fronts[0].implements} {
		assert.True(t, takes(one))
		assert.False(t, takes(common.Address{}), "none read")
	}

	named := []string{"0x6000000000000000000000000000000000000aBc", "0x6000000000000000000000000000000000000DEF"}
	cfg.Fronts[0] = withImpls(withSources(cfg.Fronts[0], named...), append([]string{}, named...)...)
	require.NoError(t, cfg.validate())
	f := cfg.Fronts[0]
	kept := []string{"0x6000000000000000000000000000000000000abc", "0x6000000000000000000000000000000000000def"}
	assert.Equal(t, kept, f.ApprovedSources)
	assert.Equal(t, kept, f.Implementations)
	for _, takes := range []func(common.Address) bool{f.approves, f.implements} {
		assert.True(t, takes(one))
		assert.True(t, takes(two))
		assert.False(t, takes(common.HexToAddress("0x6000000000000000000000000000000000000123")))
		assert.False(t, takes(common.Address{}))
	}
}

func withImpls(f Front, impls ...string) Front {
	f.Implementations = impls
	return f
}

// The inclusion allowance defaults to 1 s on chains whose blocks are under a second apart (Base, BNB Chain,
// Arbitrum One, Robinhood Chain), where a routed fill lands within about a second, and to 3 s on any other; a
// configured allowance stands on every chain.
func TestConfigInclusionAllowance(t *testing.T) {
	for _, c := range []struct {
		chain      valueobject.ChainID
		configured uint64
		want       uint64
	}{
		{valueobject.ChainIDBase, 0, 1},
		{valueobject.ChainIDBSC, 0, 1},
		{valueobject.ChainIDArbitrumOne, 0, 1},
		{valueobject.ChainIDRobinhood, 0, 1},
		{valueobject.ChainIDEthereum, 0, 3},
		{valueobject.ChainIDPolygon, 0, 3},
		{valueobject.ChainIDBase, 3, 3},
		{valueobject.ChainIDEthereum, 1, 1},
		{valueobject.ChainIDArbitrumOne, 2, 2},
		{valueobject.ChainIDRobinhood, 2, 2},
	} {
		cfg := Config{ChainID: c.chain, InclusionAllowance: c.configured}
		assert.Equal(t, c.want, cfg.inclusionAllowance(), "chain %d, configured %d", c.chain, c.configured)
	}
}

// ethFront is a front on Ethereum: the /state read at urls.
func ethFront(urls ...string) Front {
	return Front{
		Address:     "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
		DoorFactory: "0x96aff8335B2Ad024557885e76338A519DE788e95",
		Titan:       &titan.Config{URLs: urls, Timeout: 2 * time.Second},
	}
}

// On a builder chain (Ethereum) each front names the /state read (its titan block, at least one url) and fills
// through the front's own entries (the fill's Swapped, which a builder matches to place the desk's update, is logged by
// the listing's quote contract). The titan block is refused on
// any other chain, whose blocks are not the beacon chain's slots.
func TestConfigOnABuilderChain(t *testing.T) {
	cfg := Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("https://state.example/v1/1/state")}}
	require.NoError(t, cfg.validate())
	assert.True(t, cfg.Fronts[0].builder())
	plain := Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("http://127.0.0.1:8545")}}
	assert.NoError(t, plain.validate(), "a plain http url")

	baseTitan := testConfig().Fronts[0]
	baseTitan.Titan = &titan.Config{URLs: []string{"https://state.example/v1/8453/state"}}
	at := func(url string) Config {
		return Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront(url)}}
	}
	for name, bad := range map[string]Config{
		"an empty url":              {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("")}},
		"a websocket url":           {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("ws://state.example")}},
		"a file path":               {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("/tmp/state.ipc")}},
		"a url with no scheme":      {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("state.example/v1")}},
		"a titan block on Base":     {ChainID: valueobject.ChainIDBase, Fronts: []Front{baseTitan}},
		"a url that does not parse": at("http://127.0.0.1:port/v1/1/state?key=SECRETKEY"),
		"no host":                   at("http://"),
		"a query and no host":       at("http://?key=SECRETKEY"),
		"a path and no host":        at("https:///v1/1/state?key=SECRETKEY"),
		"an opaque url":             at("http:opaque?key=SECRETKEY"),
		"a space before":            at(" https://state.example/v1/1/state?key=SECRETKEY"),
		"a space after":             at("https://state.example/v1/1/state?key=SECRETKEY "),
		"a newline after":           at("https://state.example/v1/1/state?key=SECRETKEY\n"),
	} {
		err := bad.validate()
		if assert.ErrorIs(t, err, ErrInvalidConfig, name) {
			assert.NotContains(t, err.Error(), "SECRETKEY", name)
		}
	}
	assert.False(t, testConfig().Fronts[0].builder(), "Base reads no /state")
}

// A front's /state timeout is 0 (the source's default) or in (0, 10 s]: a longer one holds the front's lock that long
// on a host that hangs.
func TestConfigStateTimeout(t *testing.T) {
	for d, ok := range map[time.Duration]bool{0: true, time.Second: true, maxStateTimeout: true,
		-time.Second: false, maxStateTimeout + time.Nanosecond: false, time.Millisecond: true,
		1000: false /* 1,000 ms, written for a field in nanoseconds */} {
		f := ethFront("https://state.example/v1/1/state")
		f.Titan.Timeout = d
		cfg := Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{f}}
		if ok {
			assert.NoError(t, cfg.validate(), "%s", d)
		} else {
			assert.ErrorIs(t, cfg.validate(), ErrInvalidConfig, "%s", d)
		}
	}
	assert.Equal(t, time.Second, defaultStateTimeout)
}

// On the /state read a quote is good for its target block, and route finding stops the inclusion allowance before the
// block's time: 1,000 ms by default on Ethereum and 100 ms on BNB Chain, a configured allowance standing (in seconds
// or in milliseconds, not both). An allowance of a whole block or more would quote no state, and is refused, as is
// one under the chain's least (Ethereum's whole second, as before the allowance took milliseconds; 50 ms on BNB
// Chain); the millisecond allowance is refused on a chain read at the head.
func TestConfigBuilderInclusionAllowance(t *testing.T) {
	for _, c := range []struct {
		chain     valueobject.ChainID
		seconds   uint64
		ms        uint64
		want      uint64
		refused   bool
		titleNote string
	}{
		{chain: valueobject.ChainIDEthereum, want: 1_000, titleNote: "Ethereum's default"},
		{chain: valueobject.ChainIDEthereum, seconds: 2, want: 2_000, titleNote: "seconds on Ethereum"},
		{chain: valueobject.ChainIDEthereum, ms: 1_500, want: 1_500, titleNote: "ms on Ethereum"},
		{chain: valueobject.ChainIDEthereum, ms: 1_000, want: 1_000, titleNote: "Ethereum's least"},
		{chain: valueobject.ChainIDEthereum, ms: 999, refused: true, titleNote: "under Ethereum's second"},
		{chain: valueobject.ChainIDEthereum, seconds: 12, refused: true, titleNote: "a whole slot"},
		{chain: valueobject.ChainIDEthereum, seconds: 1, ms: 1_000, refused: true, titleNote: "both set"},
		{chain: valueobject.ChainIDBSC, want: 100, titleNote: "BNB Chain's default"},
		{chain: valueobject.ChainIDBSC, ms: 200, want: 200, titleNote: "ms on BNB Chain"},
		{chain: valueobject.ChainIDBSC, ms: 50, want: 50, titleNote: "BNB Chain's least"},
		{chain: valueobject.ChainIDBSC, ms: 49, refused: true, titleNote: "under BNB Chain's least"},
		{chain: valueobject.ChainIDBSC, ms: 450, refused: true, titleNote: "a whole BNB block"},
		{chain: valueobject.ChainIDBSC, seconds: 1, refused: true, titleNote: "a second on BNB Chain"},
		{chain: valueobject.ChainIDBase, ms: 100, refused: true, titleNote: "ms on Base"},
		{chain: valueobject.ChainIDArbitrumOne, ms: 100, refused: true, titleNote: "ms on Arbitrum One"},
		{chain: valueobject.ChainIDRobinhood, ms: 100, refused: true, titleNote: "ms on Robinhood Chain"},
	} {
		f := ethFront("https://state.example/v1/1/state")
		switch c.chain {
		case valueobject.ChainIDBase:
			f = testConfig().Fronts[0]
		case valueobject.ChainIDArbitrumOne, valueobject.ChainIDRobinhood:
			f = withBaseTime(testConfig().Fronts[0], "")
		case valueobject.ChainIDBSC:
			f = bnbFront("https://state.example/v1/56/state")
		}
		cfg := Config{ChainID: c.chain, InclusionAllowance: c.seconds, InclusionAllowanceMs: c.ms, Fronts: []Front{f}}
		if c.refused {
			assert.ErrorIs(t, cfg.validate(), ErrInvalidConfig, c.titleNote)
			continue
		}
		require.NoError(t, cfg.validate(), c.titleNote)
		assert.Equal(t, c.want, cfg.builderAllowanceMs(), c.titleNote)
	}
}

// A chain read at the head takes no titan block: no builder there places a desk's update.
func TestConfigRefusesTitanOnAChainReadAtTheHead(t *testing.T) {
	for _, cid := range []valueobject.ChainID{valueobject.ChainIDBase, valueobject.ChainIDArbitrumOne,
		valueobject.ChainIDRobinhood} {
		f := testConfig().Fronts[0]
		require.NoError(t, (&Config{ChainID: cid, Fronts: []Front{f}}).validate(), "chain %d", cid)
		f = withTitan(f, &titan.Config{URLs: []string{"https://state.example/state"}})
		assert.ErrorIs(t, (&Config{ChainID: cid, Fronts: []Front{f}}).validate(), ErrInvalidConfig, "chain %d", cid)
	}
}

// bnbFront is ethFront on BNB Chain: its /state read's timeout its chain's default.
func bnbFront(urls ...string) Front {
	f := ethFront(urls...)
	f.Titan.Timeout = 0
	return f
}

// BNB Chain's front is a builder build, read through /state as Ethereum's is: a front there names its /state urls, and
// one that names none reads the protocol's own. Its chain's tip floor is 0.1
// gwei, and its /state read runs on its 450 ms blocks: one fetch shared for 100 ms, a 100 ms merge window and a
// 400 ms timeout where the config sets none, and no configured timeout past one block. 48club's subscription is BNB
// Chain's alone, over a websocket url.
func TestConfigOnBNBChain(t *testing.T) {
	cfg := Config{ChainID: valueobject.ChainIDBSC, Fronts: []Front{bnbFront("https://state.example/v1/56/state")}}
	require.NoError(t, cfg.validate())
	assert.True(t, cfg.clock().stream)
	for timeout, ok := range map[time.Duration]bool{450 * time.Millisecond: true, 451 * time.Millisecond: false,
		2 * time.Second: false} {
		c := Config{ChainID: valueobject.ChainIDBSC, Fronts: []Front{bnbFront("https://state.example/v1/56/state")}}
		c.Fronts[0].Titan.Timeout = timeout
		if ok {
			assert.NoError(t, c.validate(), "%s", timeout)
		} else {
			assert.ErrorIs(t, c.validate(), ErrInvalidConfig, "%s", timeout)
		}
	}
	for name, c := range map[string]Config{
		"over https":  {ChainID: valueobject.ChainIDBSC, Fronts: []Front{bnbFront("https://s.example")}},
		"on Ethereum": {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("wss://s.example")}},
	} {
		c.Fronts[0].StateMethod = methodStream
		assert.ErrorIs(t, c.validate(), ErrInvalidConfig, "%s %s", methodStream, name)
	}
	assert.True(t, cfg.builder())
	assert.True(t, cfg.Fronts[0].builder())
	assert.False(t, cfg.clock().beacon)
	assert.Equal(t, uint64(450), cfg.clock().blockMs)
	assert.True(t, cfg.clock().msPrecompile)
	assert.False(t, cfg.tipCapOK(99_999_999))
	assert.True(t, cfg.tipCapOK(100_000_000))
	assert.True(t, cfg.tipCapOK(0), "a cap of 0 is no cap on a builder build")

	tr, err := NewPoolTracker(&cfg, nil)
	require.NoError(t, err)
	assert.Equal(t, 100*time.Millisecond, tr.stateEvery)
	f := cfg.Fronts[0]
	f.Titan.Timeout = 0
	assert.Equal(t, 400*time.Millisecond, tr.stateTimeout(&f))
	f.Titan.Timeout = 300 * time.Millisecond
	assert.Equal(t, 300*time.Millisecond, tr.stateTimeout(&f))

	eth := Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("https://state.example/v1/1/state")}}
	require.NoError(t, eth.validate())
	te, err := NewPoolTracker(&eth, nil)
	require.NoError(t, err)
	assert.Equal(t, stateShareWindow, te.stateEvery, "Ethereum's share window stands")
	f.Titan.Timeout = 0
	assert.Equal(t, defaultStateTimeout, te.stateTimeout(&f), "Ethereum's timeout stands")

	bad := Config{ChainID: valueobject.ChainIDBSC, Fronts: []Front{withTitan(ethFront(), nil)}}
	bad.Fronts[0].StateMethod = methodStream
	require.ErrorIs(t, bad.validate(), ErrInvalidConfig, "48club's stream has no url of the protocol's")
	_, terr := NewPoolTracker(&bad, nil)
	assert.ErrorIs(t, terr, ErrInvalidConfig)
	_, lerr := NewPoolsListUpdater(&bad, nil)
	assert.ErrorIs(t, lerr, ErrInvalidConfig)
}

// On each of the protocol's five chains the chain id alone is a whole config, for the lister, the tracker and the event
// parser: the protocol's front and door factory, its list of approved desks, ruling a day, 0.1 gwei as the least tip cap
// (Ethereum's 2 gwei), Base's millisecond-time predeploy on Base alone, and the protocol's /state on the two builder
// chains alone. On any other chain nothing is filled.
func TestConfigOfTheChainAlone(t *testing.T) {
	const api = "https://api.efficientdex.com/v1/"
	for id, c := range map[valueobject.ChainID]struct {
		path, baseTime string
		state          bool
		tip            uint64
	}{
		valueobject.ChainIDEthereum:    {path: "1", state: true, tip: 2_000_000_000},
		valueobject.ChainIDBSC:         {path: "56", state: true, tip: 100_000_000},
		valueobject.ChainIDBase:        {path: "8453", baseTime: "0x4200000000000000000000000000000000000030", tip: 100_000_000},
		valueobject.ChainIDArbitrumOne: {path: "42161", tip: 100_000_000},
		valueobject.ChainIDRobinhood:   {path: "4663", tip: 100_000_000},
	} {
		for name, load := range map[string]func(*Config) (*approvedDesks, error){
			"lister": func(cfg *Config) (*approvedDesks, error) {
				u, err := NewPoolsListUpdater(cfg, nil)
				require.NoError(t, err)
				return u.desks, err
			},
			"tracker": func(cfg *Config) (*approvedDesks, error) {
				tr, err := NewPoolTracker(cfg, nil)
				require.NoError(t, err)
				return tr.desks, err
			},
			"event parser": func(cfg *Config) (*approvedDesks, error) {
				p := NewPoolFactory(cfg, nil)
				assert.Len(t, p.fronts, 1)
				return p.desks, p.cfgErr
			},
		} {
			cfg := &Config{ChainID: id}
			desks, err := load(cfg)
			require.NoError(t, err, "chain %d, %s", id, name)
			assert.Equal(t, api+c.path+"/approved-desks", desks.url, "chain %d, %s", id, name)
			assert.Equal(t, 24*time.Hour, desks.maxAge, "chain %d, %s", id, name)
			assert.Equal(t, c.tip, cfg.minTipCapWei(), "chain %d, %s", id, name)
			require.Len(t, cfg.Fronts, 1, "chain %d, %s", id, name)
			f := cfg.Fronts[0]
			assert.Equal(t, "0x0000000000aa12e24c43369a03a4b916d3cd7ced", f.Address, "chain %d, %s", id, name)
			assert.Equal(t, "0x96aff8335b2ad024557885e76338a519de788e95", f.DoorFactory, "chain %d, %s", id, name)
			assert.Equal(t, c.baseTime, f.BaseTime, "chain %d, %s", id, name)
			if !c.state {
				assert.Nil(t, f.Titan, "chain %d, %s", id, name)
				continue
			}
			assert.Equal(t, &titan.Config{URLs: []string{api + c.path + "/state"}}, f.Titan, "chain %d, %s", id, name)
		}
	}
	other := Config{ChainID: valueobject.ChainIDPolygon}
	assert.ErrorIs(t, other.validate(), ErrInvalidConfig)
	assert.Empty(t, other.ApprovedDesksURL)
}

// What a config sets stands beside the defaults, and a titan block another source may share is never written.
func TestConfigDefaultsLeaveWhatIsSet(t *testing.T) {
	const front, factory = "0x6000000000000000000000000000000000000abc", "0x6000000000000000000000000000000000000def"
	own := &titan.Config{URLs: []string{"https://state.example"}, Timeout: time.Second}
	cfg := Config{ChainID: valueobject.ChainIDEthereum, ApprovedDesksURL: "https://desks.example/list",
		ApprovedDesksMaxAge: 600, MinTipCapWei: 7,
		Fronts: []Front{{Address: front, DoorFactory: factory, Titan: own}}}
	require.NoError(t, cfg.validate())
	assert.Equal(t, front, cfg.Fronts[0].Address)
	assert.Equal(t, factory, cfg.Fronts[0].DoorFactory)
	assert.Same(t, own, cfg.Fronts[0].Titan)
	assert.Equal(t, uint64(7), cfg.minTipCapWei())
	desks := newApprovedDesks(&cfg)
	assert.Equal(t, "https://desks.example/list", desks.url)
	assert.Equal(t, 10*time.Minute, desks.maxAge)

	shared := &titan.Config{Timeout: 300 * time.Millisecond}
	bnb := Config{ChainID: valueobject.ChainIDBSC, Fronts: []Front{{Titan: shared}}}
	require.NoError(t, bnb.validate())
	assert.Empty(t, shared.URLs)
	assert.Equal(t, 300*time.Millisecond, bnb.Fronts[0].Titan.Timeout)
	assert.Equal(t, []string{"https://api.efficientdex.com/v1/56/state"}, bnb.Fronts[0].Titan.URLs)

	// "none" leaves the config's own desks alone, however often the config is loaded
	alone := testConfig()
	for range 2 {
		require.NoError(t, alone.validate())
		assert.Empty(t, newApprovedDesks(alone).url)
	}
	assert.ElementsMatch(t, storageTestDesks(), approvedHex(newApprovedDesks(alone)))
}

func TestConfigCallsAtOnce(t *testing.T) {
	for chain, want := range map[valueobject.ChainID]int{
		valueobject.ChainIDEthereum: 1, valueobject.ChainIDBase: 1, valueobject.ChainIDArbitrumOne: 1,
		valueobject.ChainIDRobinhood: 1, valueobject.ChainIDBSC: 4,
	} {
		cfg := Config{ChainID: chain}
		require.NoError(t, cfg.validate())
		assert.Equal(t, want, cfg.callsAtOnce(), "chain %d", chain)
		for _, n := range []uint64{1, 2, 16} {
			cfg.CallsAtOnce = n
			require.NoError(t, cfg.validate())
			assert.EqualValues(t, n, cfg.callsAtOnce())
		}
		cfg.CallsAtOnce = 17
		assert.ErrorIs(t, cfg.validate(), ErrInvalidConfig)
	}
}

// approvedHex is the desks d approves, in hex.
func approvedHex(d *approvedDesks) (out []string) {
	for _, a := range d.list() {
		out = append(out, hexutil.Encode(a[:]))
	}
	return out
}

func withTitan(f Front, c *titan.Config) Front {
	f.Titan = c
	return f
}

// refusesFront checks that a front is taken with each of good's settings, and refused at load with each of bad's.
func refusesFront(t *testing.T, good []string, bad map[string]string) {
	t.Helper()
	for _, settings := range good {
		assert.NoError(t, setFront(t, testConfig(), settings).validate(), settings)
	}
	for name, settings := range bad {
		assert.ErrorIs(t, setFront(t, testConfig(), settings).validate(), ErrInvalidConfig, name)
	}
}

// A pool version a front names is past the one this source reads, named once: an older build answers no compliance
// hook.
func TestConfigPoolCodeVersions(t *testing.T) {
	refusesFront(t, []string{`{}`, `{"poolCodeVersions":[]}`, `{"poolCodeVersions":[6]}`, `{"poolCodeVersions":[7,6]}`},
		map[string]string{
			"version 0": `{"poolCodeVersions":[0]}`,
			"version 1": `{"poolCodeVersions":[1]}`,
			"version 3": `{"poolCodeVersions":[6,3]}`,
			"version 4": `{"poolCodeVersions":[4]}`,
			"version 5": `{"poolCodeVersions":[5]}`,
			"twice":     `{"poolCodeVersions":[6,7,6]}`,
		})
}

// The whole config of the live Ethereum front is where it is, whose quotes to serve and the /state urls.
func TestConfigOfTheLiveEthereumFront(t *testing.T) {
	var cfg Config
	require.NoError(t, json.Unmarshal([]byte(`{
		"chainID": 1,
		"approvedDesks": ["0x7B5E145257eCb84Aa35c748b9941df564750a1d0"],
		"fronts": [{
			"address": "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
			"doorFactory": "0x96aff8335B2Ad024557885e76338A519DE788e95",
			"titan": {"urls": ["https://state.example/v1/1/state"]}
		}]
	}`), &cfg))
	require.NoError(t, cfg.validate())
	f := cfg.Fronts[0]
	assert.True(t, f.implements(common.HexToAddress("0x846F1436b049bbA0631B8CE17F9FDb7d47468a26")), "today's")
	assert.True(t, f.implements(common.HexToAddress("0x6000000000000000000000000000000000000101")), "an upgrade's")
	assert.True(t, f.reads(5))
	assert.False(t, f.reads(3))
}
