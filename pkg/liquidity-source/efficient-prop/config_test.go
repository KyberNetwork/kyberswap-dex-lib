package efficientprop

import (
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/titan"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestConfigValidate(t *testing.T) {
	cfg := Config{ChainID: valueobject.ChainIDBase, Fronts: []Front{{
		Address:         "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
		DoorFactory:     "0x96aff8335B2Ad024557885e76338A519DE788e95",
		Implementations: []string{"0x6000000000000000000000000000000000000001"},
		BaseTime:        "0x4200000000000000000000000000000000000030",
	}}}
	require.NoError(t, cfg.validate())
	assert.Equal(t, "0x0000000000aa12e24c43369a03a4b916d3cd7ced", cfg.Fronts[0].Address)
	assert.Equal(t, "0x96aff8335b2ad024557885e76338a519de788e95", cfg.Fronts[0].DoorFactory)
	assert.Equal(t, defaultMaxListings, cfg.maxListings())
	assert.Equal(t, DexType, cfg.dexID())

	for name, bad := range map[string]Config{
		"no chain":   {Fronts: cfg.Fronts},
		"no fronts":  {ChainID: valueobject.ChainIDBase},
		"no factory": {ChainID: valueobject.ChainIDBase, Fronts: []Front{{Address: cfg.Fronts[0].Address}}},
		"zero front": {ChainID: valueobject.ChainIDBase, Fronts: []Front{{
			Address: "0x0000000000000000000000000000000000000000", DoorFactory: cfg.Fronts[0].DoorFactory}}},
		"malformed": {ChainID: valueobject.ChainIDBase, Fronts: []Front{{Address: "front",
			DoorFactory: cfg.Fronts[0].DoorFactory}}},
		"front twice":      {ChainID: valueobject.ChainIDBase, Fronts: []Front{cfg.Fronts[0], cfg.Fronts[0]}},
		"negative scans":   {ChainID: valueobject.ChainIDBase, Fronts: cfg.Fronts, MaxListings: -1},
		"malformed source": {ChainID: valueobject.ChainIDBase, Fronts: []Front{withSources(cfg.Fronts[0], "lane")}},
		"zero source": {ChainID: valueobject.ChainIDBase, Fronts: []Front{withSources(cfg.Fronts[0],
			"0x0000000000000000000000000000000000000000")}},
		"no implementation":        {ChainID: valueobject.ChainIDBase, Fronts: []Front{withImpls(cfg.Fronts[0])}},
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

// A front's millisecond-time address is optional where its clock reads no block count, and lowercased where set.
func TestConfigBaseTime(t *testing.T) {
	cfg := Config{ChainID: valueobject.ChainIDBase, Fronts: []Front{withBaseTime(testConfig().Fronts[0], "")}}
	require.NoError(t, cfg.validate(), "not required by the config alone")
	cfg.Fronts[0].BaseTime = "0x420000000000000000000000000000000000003A"
	require.NoError(t, cfg.validate())
	assert.Equal(t, "0x420000000000000000000000000000000000003a", cfg.Fronts[0].BaseTime)
}

func withSources(f Front, srcs ...string) Front {
	f.ApprovedSources = srcs
	return f
}

// A front's approved price sources are optional, none by default; each is a nonzero address, kept lowercased, and the
// front approves exactly those.
func TestConfigApprovedSources(t *testing.T) {
	cfg := Config{ChainID: valueobject.ChainIDBase, Fronts: []Front{{
		Address:         "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
		DoorFactory:     "0x96aff8335B2Ad024557885e76338A519DE788e95",
		Implementations: []string{"0x6000000000000000000000000000000000000001"},
	}}}
	require.NoError(t, cfg.validate())
	assert.Empty(t, cfg.Fronts[0].ApprovedSources, "none by default")
	assert.False(t, cfg.Fronts[0].approves(common.HexToAddress("0x5000000000000000000000000000000000000aBc")))

	cfg.Fronts[0].ApprovedSources = []string{"0x5000000000000000000000000000000000000aBc"}
	require.NoError(t, cfg.validate())
	assert.Equal(t, []string{"0x5000000000000000000000000000000000000abc"}, cfg.Fronts[0].ApprovedSources)
	assert.True(t, cfg.Fronts[0].approves(common.HexToAddress("0x5000000000000000000000000000000000000ABC")))
	assert.False(t, cfg.Fronts[0].approves(common.HexToAddress("0x5000000000000000000000000000000000000def")))
	assert.False(t, cfg.Fronts[0].approves(common.Address{}), "the zero address is no source")
}

func withImpls(f Front, impls ...string) Front {
	f.Implementations = impls
	return f
}

// A front's implementations are required, with no default: the source reads the front's storage by its layout and
// mirrors its clock and pricing rules, so it quotes a front only while its proxy runs a listed implementation. Each is
// a nonzero address, kept lowercased.
func TestConfigImplementations(t *testing.T) {
	cfg := Config{ChainID: valueobject.ChainIDBase, Fronts: []Front{{
		Address:         "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
		DoorFactory:     "0x96aff8335B2Ad024557885e76338A519DE788e95",
		Implementations: []string{"0x6000000000000000000000000000000000000aBc", "0x6000000000000000000000000000000000000DEF"},
	}}}
	require.NoError(t, cfg.validate())
	assert.Equal(t, []string{"0x6000000000000000000000000000000000000abc", "0x6000000000000000000000000000000000000def"},
		cfg.Fronts[0].Implementations)
	assert.True(t, cfg.Fronts[0].implements(common.HexToAddress("0x6000000000000000000000000000000000000ABC")))
	assert.True(t, cfg.Fronts[0].implements(common.HexToAddress("0x6000000000000000000000000000000000000def")))
	assert.False(t, cfg.Fronts[0].implements(common.HexToAddress("0x6000000000000000000000000000000000000123")))
	assert.False(t, cfg.Fronts[0].implements(common.Address{}))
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
		Address:         "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
		DoorFactory:     "0x96aff8335B2Ad024557885e76338A519DE788e95",
		CellCodehash:    "0x531DBE74BE7F7326B30D9D2BF030853193A26AADF59185A30B26F4A3C17A9E07",
		Layout:          LayoutBuilder,
		Implementations: []string{"0x6000000000000000000000000000000000000001"},
		Titan:           &titan.Config{URLs: urls, Timeout: 2 * time.Second},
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

	noTitan := ethFront()
	noTitan.Titan = nil
	baseTitan := testConfig().Fronts[0]
	baseTitan.Titan = &titan.Config{URLs: []string{"https://state.example/v1/8453/state"}}
	at := func(url string) Config {
		return Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront(url)}}
	}
	for name, bad := range map[string]Config{
		"no titan block on Ethereum": {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{noTitan}},
		"no url":                     {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront()}},
		"an empty url":               {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("")}},
		"a websocket url":            {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("ws://state.example")}},
		"a file path":                {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("/tmp/state.ipc")}},
		"a url with no scheme":       {ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("state.example/v1")}},
		"a titan block on Base":      {ChainID: valueobject.ChainIDBase, Fronts: []Front{baseTitan}},
		"a url that does not parse":  at("http://127.0.0.1:port/v1/1/state?key=SECRETKEY"),
		"no host":                    at("http://"),
		"a query and no host":        at("http://?key=SECRETKEY"),
		"a path and no host":         at("https:///v1/1/state?key=SECRETKEY"),
		"an opaque url":              at("http:opaque?key=SECRETKEY"),
		"a space before":             at(" https://state.example/v1/1/state?key=SECRETKEY"),
		"a space after":              at("https://state.example/v1/1/state?key=SECRETKEY "),
		"a newline after":            at("https://state.example/v1/1/state?key=SECRETKEY\n"),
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

func withCell(f Front, h string) Front {
	f.CellCodehash = h
	return f
}

func withLayout(f Front, l string) Front {
	f.Layout = l
	return f
}

// On a builder chain (Ethereum, BNB Chain) the per-desk coverage rule runs, so each front names its quote contract's
// layout (only "builder") and its desk contracts' code hash: any other layout, none, or a missing, zero or short hash
// is refused at load. On a chain read at the head (Base) no quote contract is read, so neither applies: both must be
// unset, and are refused if set, with a message that says why.
func TestConfigLayoutAndCellCodehashByChain(t *testing.T) {
	f := ethFront("https://state.example/v1/1/state")
	require.NoError(t, (&Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{f}}).validate())
	for name, bad := range map[string]Front{
		"no layout":                    withLayout(f, ""),
		"another layout":               withLayout(f, "storage"),
		"layout in caps":               withLayout(f, "Builder"),
		"no codehash":                  withCell(f, ""),
		"zero codehash":                withCell(f, "0x"+strings.Repeat("0", 64)),
		"short codehash":               withCell(f, "0x4b9c"),
		"unknown codehash":             withCell(f, "0x9d1e3c1c5f0c7b0f6a2e4d7b8c3a5e1f2b4d6c8a0e9f1a3b5c7d9e0f2a4b6c8d"),
		"old-gen builder codehash":     withCell(f, "0xb4f7512e65eee793ac5939d62b8383d8544eb1ca850c276fd706e97a0b7938de"),
		"storage codehash on Ethereum": withCell(f, "0xade6bed471ff001d34bbcfe90483318afba0d247129f26795e32f0c9817daef0"),
	} {
		cfg := Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{bad}}
		err := cfg.validate()
		require.ErrorIs(t, err, ErrInvalidConfig, name)
		assert.Contains(t, err.Error(), "fronts[0]", name)
		_, perr := NewPoolsListUpdater(&cfg, nil)
		assert.ErrorIs(t, perr, ErrInvalidConfig, name)
		_, terr := NewPoolTracker(&cfg, nil)
		assert.ErrorIs(t, terr, ErrInvalidConfig, name)
		assert.ErrorIs(t, NewPoolFactory(&cfg, nil).cfgErr, ErrInvalidConfig, name)
	}
	for _, cid := range []valueobject.ChainID{valueobject.ChainIDBase, valueobject.ChainIDArbitrumOne, valueobject.ChainIDRobinhood} {
		headFront := testConfig().Fronts[0]
		if cid != valueobject.ChainIDBase {
			headFront = withBaseTime(headFront, "")
		}
		require.NoError(t, (&Config{ChainID: cid, Fronts: []Front{headFront}}).validate(), "chain %d", cid)
		for name, bad := range map[string]Front{
			"layout on storage chain":   withLayout(headFront, LayoutBuilder),
			"codehash on storage chain": withCell(headFront, f.CellCodehash),
		} {
			cfg := Config{ChainID: cid, Fronts: []Front{bad}}
			err := cfg.validate()
			require.ErrorIs(t, err, ErrInvalidConfig, "chain %d: %s", cid, name)
			assert.Contains(t, err.Error(), "read at the head", "chain %d: %s", cid, name)
		}
		withTitanFront := withTitan(headFront, &titan.Config{URLs: []string{"https://state.example/state"}})
		assert.ErrorIs(t, (&Config{ChainID: cid, Fronts: []Front{withTitanFront}}).validate(), ErrInvalidConfig,
			"chain %d: titan refused on storage chain", cid)
		withBundle := headFront
		withBundle.BundleOnly = true
		assert.ErrorIs(t, (&Config{ChainID: cid, Fronts: []Front{withBundle}}).validate(), ErrInvalidConfig,
			"chain %d: bundleOnly refused on storage chain", cid)
	}
}

// bnbFront is ethFront on BNB Chain: its /state read's timeout its chain's default, and bundleOnly set.
func bnbFront(urls ...string) Front {
	f := ethFront(urls...)
	f.Titan.Timeout, f.BundleOnly = 0, true
	return f
}

// BNB Chain's front is a builder build, read through /state as Ethereum's is: a front there names its layout, its desk
// code hash and its /state urls, and one read at the head (none of them) is refused. Its chain's tip floor is 0.1
// gwei, and its /state read runs on its 450 ms blocks: one fetch shared for 100 ms, a 100 ms merge window and a
// 400 ms timeout where the config sets none, and no configured timeout past one block. bundleOnly is BNB Chain's
// alone: off, the config loads and its listings are idle (TestBNBQuotesOnlyAFrontWhoseRoutesAreBundles); set on any
// other chain, it is refused.
func TestConfigOnBNBChain(t *testing.T) {
	cfg := Config{ChainID: valueobject.ChainIDBSC, Fronts: []Front{bnbFront("https://state.example/v1/56/state")}}
	require.NoError(t, cfg.validate())
	assert.True(t, cfg.clock().bundleOnly)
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
	off := Config{ChainID: valueobject.ChainIDBSC, Fronts: []Front{bnbFront("https://state.example/v1/56/state")}}
	off.Fronts[0].BundleOnly = false
	assert.NoError(t, off.validate(), "bundleOnly off loads")
	ethBundle := Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{ethFront("https://s.example/v1/1/state")}}
	ethBundle.Fronts[0].BundleOnly = true
	assert.ErrorIs(t, ethBundle.validate(), ErrInvalidConfig, "bundleOnly on Ethereum")
	baseBundle := testConfig()
	baseBundle.Fronts[0].BundleOnly = true
	assert.ErrorIs(t, baseBundle.validate(), ErrInvalidConfig, "bundleOnly on Base")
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

	for name, fr := range map[string]Front{"read at the head": testConfig().Fronts[0],
		"no titan block": withTitan(ethFront(), nil)} {
		bad := Config{ChainID: valueobject.ChainIDBSC, Fronts: []Front{fr}}
		require.ErrorIs(t, bad.validate(), ErrInvalidConfig, name)
		_, terr := NewPoolTracker(&bad, nil)
		assert.ErrorIs(t, terr, ErrInvalidConfig, name)
		_, lerr := NewPoolsListUpdater(&bad, nil)
		assert.ErrorIs(t, lerr, ErrInvalidConfig, name)
	}
}

func withTitan(f Front, c *titan.Config) Front {
	f.Titan = c
	return f
}

// A listing's own gas is named once, by its id, with both figures measured, and never for a listing its front's
// credit listings name: on a builder chain and on any other.
func TestListingGasConfig(t *testing.T) {
	eth := func(credit []CreditListing, g ...ListingGas) Config {
		f := ethFront("https://state.example/v1/1/state")
		f.CreditListings, f.ListingGas = credit, g
		return Config{ChainID: valueobject.ChainIDEthereum, Fronts: []Front{f}}
	}
	own := ListingGas{Listing: 3, BaseIn: 145_430, QuoteIn: 136_333}
	good := eth(nil, own, ListingGas{Listing: 2, BaseIn: 144_744, QuoteIn: 138_338})
	require.NoError(t, good.validate())
	assert.Equal(t, &good.Fronts[0].ListingGas[0], good.Fronts[0].listingGas(3))
	assert.Nil(t, good.Fronts[0].listingGas(4))
	base := *testConfig()
	base.Fronts[0].ListingGas = []ListingGas{own}
	require.NoError(t, base.validate(), "on a chain read at the head too")

	zero, huge, noID, wide := own, own, own, own
	zero.QuoteIn, huge.BaseIn, noID.Listing, wide.Listing = 0, maxCreditGas+1, 0, 1<<24
	credit := []CreditListing{{Listing: 3, CustodyBaseIn: 1, CustodyQuoteIn: 1}}
	for name, bad := range map[string]Config{
		"a figure missing":  eth(nil, zero),
		"a figure too high": eth(nil, huge),
		"no listing":        eth(nil, noID),
		"past 24 bits":      eth(nil, wide),
		"named twice":       eth(nil, own, own),
		"a credit listing":  eth(credit, own),
	} {
		assert.ErrorIs(t, bad.validate(), ErrInvalidConfig, name)
	}
}

// A front upgrade moves the proxy to a new implementation and a rollback puts the old one back, so a config that lists
// both keeps the front quoted across either, and one that lists the old alone loses it at the upgrade. Exercises the
// landed Ethereum implementation beside synthetic upgrade allow-list candidates across supported chains.
func TestConfigImplementationsHoldTheLiveAndTheUpgradedOne(t *testing.T) {
	const (
		current          = "0xB375Cd472B8a13Ef11446F5b28D4fE7723C204a3" // landed Ethereum implementation
		synthEthUpgraded = "0x6000000000000000000000000000000000000101"
	)
	third := common.HexToAddress("0x000000000000000000000000000000000000dead")
	for _, c := range []struct {
		name     string
		cfg      func() *Config
		upgraded string
	}{
		{"Ethereum", func() *Config { return ethConfig("http://state") }, synthEthUpgraded},
		{"BNB Chain", func() *Config { return bnbConfig("http://state") }, ""},
		{"Base", func() *Config { return testConfig() }, "0x6000000000000000000000000000000000000102"},
		{"Arbitrum One", func() *Config {
			cfg := testConfig()
			cfg.ChainID = valueobject.ChainIDArbitrumOne
			return cfg
		}, "0x6000000000000000000000000000000000000103"},
		{"Robinhood Chain", func() *Config {
			cfg := testConfig()
			cfg.ChainID = valueobject.ChainIDRobinhood
			return cfg
		}, "0x6000000000000000000000000000000000000104"},
	} {
		listed := []string{current}
		if c.upgraded != "" {
			listed = []string{current, c.upgraded}
		}
		for _, order := range [][]string{listed, {listed[len(listed)-1], listed[0]}} {
			cfg := c.cfg()
			cfg.Fronts[0].Implementations = order
			require.NoError(t, cfg.validate(), c.name)
			f := cfg.Fronts[0]
			assert.True(t, f.implements(common.HexToAddress(current)), "%s: the current implementation", c.name)
			if c.upgraded != "" {
				assert.True(t, f.implements(common.HexToAddress(c.upgraded)), "%s: the synthetic upgraded one", c.name)
			}
			assert.False(t, f.implements(third), "%s: a third", c.name)
			assert.False(t, f.implements(common.Address{}), "%s: none read", c.name)
		}
		// the list of one chain names no other chain's implementation
		if c.name != "Ethereum" {
			cfg := c.cfg()
			cfg.Fronts[0].Implementations = []string{current}
			require.NoError(t, cfg.validate(), c.name)
			assert.False(t, cfg.Fronts[0].implements(common.HexToAddress(synthEthUpgraded)),
				"%s: Ethereum's synthetic upgraded implementation is a third here", c.name)
		}
	}
}

// The landed Ethereum listing 1 (wstETH/WETH, creditMode=2) config uses creditListings with landed front,
// listing-door factory, implementation, Desk 1, and Stork Fast ID 1 source contract.
func TestConfigLandedEthereumListing1CreditExample(t *testing.T) {
	cfg := Config{
		DexID:              DexType,
		ChainID:            valueobject.ChainIDEthereum,
		InclusionAllowance: 1,
		ApprovedDesks:      []string{"0x7B5E145257eCb84Aa35c748b9941df564750a1d0"},
		Fronts: []Front{{
			Address:      "0x0000000000aA12e24c43369A03A4b916D3Cd7CED",
			DoorFactory:  "0x96aff8335B2Ad024557885e76338A519DE788e95",
			Layout:       LayoutBuilder,
			CellCodehash: "0x531dbe74be7f7326b30d9d2bf030853193a26aadf59185a30b26f4a3c17a9e07",
			Implementations: []string{
				"0xB375Cd472B8a13Ef11446F5b28D4fE7723C204a3",
				"0x846F1436b049bbA0631B8CE17F9FDb7d47468a26",
			},
			ApprovedSources: []string{"0xa9cf6aE895ADf960fc890cA6D1F6A61f339D9E5E"},
			Titan:           &titan.Config{URLs: []string{"https://state.example/v1/1/state"}},
			CreditListings: []CreditListing{{
				Listing:        1,
				CustodyBaseIn:  168_000,
				CustodyQuoteIn: 167_000,
				RouteBaseIn:    0,
				RouteQuoteIn:   0,
			}},
		}},
	}
	require.NoError(t, cfg.validate())
	f := cfg.Fronts[0]
	assert.True(t, f.implements(common.HexToAddress("0xB375Cd472B8a13Ef11446F5b28D4fE7723C204a3")))
	assert.True(t, f.implements(common.HexToAddress("0x846F1436b049bbA0631B8CE17F9FDb7d47468a26")))
	assert.True(t, f.approves(priceContract(common.HexToAddress(f.Address), 1)))
	cg := f.creditListing(1)
	require.NotNil(t, cg)
	assert.Equal(t, int64(168_000), cg.CustodyBaseIn)
	assert.Equal(t, int64(167_000), cg.CustodyQuoteIn)
	assert.Zero(t, cg.RouteBaseIn, "unmeasured credit routes stay disabled")
	assert.Zero(t, cg.RouteQuoteIn, "unmeasured credit routes stay disabled")
}
