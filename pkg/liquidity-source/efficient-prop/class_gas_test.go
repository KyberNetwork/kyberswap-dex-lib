package efficientprop

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	// noOwnGas drops the test listings' own gas (Front.ListingGas), and classFive gives version 5's pools a figure on
	// their hook pair, the base (token 0) in and the quote in
	noOwnGas  = `{"listingGas":null}`
	classFive = `{"classGas":[{"poolCodeVersion":5,"hookBaseIn":151000,"hookQuoteIn":142000}]}`
)

// chargedOf is what the simulator of state p charges a fill of each direction's first size.
func chargedOf(t *testing.T, p entity.Pool) (gas [2]int64) {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	e := extraOf(t, p)
	for dir, l := range e.ladders() {
		require.NotEmpty(t, l, "direction %d", dir)
		res, err := calc(sim, p.Tokens[dir].Address, p.Tokens[1-dir].Address, l[0][0].ToBig(), nil)
		require.NoError(t, err)
		gas[dir] = res.Gas
	}
	return gas
}

// builtIn sets the built-in class figures of version 5's pools on the hook rigs' two chains for the test's length.
func builtIn(t *testing.T, figures chainClassGas) {
	t.Helper()
	for _, id := range []valueobject.ChainID{valueobject.ChainIDBase, valueobject.ChainIDEthereum} {
		key := classGasKey{chainID: id, poolCodeVersion: poolCodeVersionCurrent}
		saved := classGasByChainVersion[key]
		t.Cleanup(func() { classGasByChainVersion[key] = saved })
		classGasByChainVersion[key] = figures
	}
}

// A listing its front's config names no gas for is charged its class's figure: the built-in table's, or where that has
// none the front's own (classGas), by the pool's version and the pair's place. A figure of 0 is unmeasured in either:
// a class with one input in neither place is not quoted, for a reason no new block lifts.
func TestAClassIsChargedTheConfigsFigureWhereTheTableHasNone(t *testing.T) {
	as := func(*fakeChain) {}
	past := func(c *fakeChain) { c.listings[1].view.QuoteIndex = 2 }
	asset := func(c *fakeChain) { c.listings[1].view.PairWord = big.NewInt(1<<8 | 1<<pairAssetBit) }
	six := func(c *fakeChain) { c.poolCodeVersion = 6 }
	for _, c := range []struct {
		name     string
		settings []string
		table    chainClassGas
		set      func(*fakeChain)
		want     [2]int64 // zero: not quoted, and idle
	}{
		{"no figure anywhere", []string{noOwnGas}, chainClassGas{}, as, [2]int64{}},
		{"the config's", []string{noOwnGas, classFive}, chainClassGas{}, as, [2]int64{151_000, 142_000}},
		{"the listing's own first", []string{classFive}, chainClassGas{}, as, [2]int64{testGasBaseIn, testGasQuoteIn}},
		{"the built-in first", []string{noOwnGas, classFive}, chainClassGas{hookBaseIn: 111_000, hookQuoteIn: 112_000}, as,
			[2]int64{111_000, 112_000}},
		{"the built-in base in, the config's quote in", []string{noOwnGas, classFive}, chainClassGas{hookBaseIn: 111_000},
			as, [2]int64{111_000, 142_000}},
		{"the quote in unmeasured",
			[]string{noOwnGas, `{"classGas":[{"poolCodeVersion":5,"hookBaseIn":151000,"pastQuoteIn":9}]}`}, chainClassGas{}, as,
			[2]int64{}},
		{"a pair past the hook pair, no figure for it", []string{noOwnGas, classFive}, chainClassGas{}, past, [2]int64{}},
		{"a pair past the hook pair", []string{noOwnGas, `{"classGas":[{"poolCodeVersion":5,"hookBaseIn":151000,` +
			`"hookQuoteIn":142000,"pastBaseIn":163000,"pastQuoteIn":164000}]}`}, chainClassGas{}, past,
			[2]int64{163_000, 164_000}},
		{"an asset-module pair, which no class figure holds", []string{noOwnGas, classFive}, chainClassGas{}, asset,
			[2]int64{}},
		{"an asset-module pair with figures of its own", []string{classFive}, chainClassGas{}, asset,
			[2]int64{testGasBaseIn, testGasQuoteIn}},
		{"another version's figure", []string{noOwnGas, `{"poolCodeVersions":[6],"classGas":[{"poolCodeVersion":6,` +
			`"hookBaseIn":151000,"hookQuoteIn":142000}]}`}, chainClassGas{}, as, [2]int64{}},
		{"a later version's own", []string{noOwnGas, `{"poolCodeVersions":[6],"classGas":[{"poolCodeVersion":5,` +
			`"hookBaseIn":151000,"hookQuoteIn":142000},{"poolCodeVersion":6,"hookBaseIn":171000,"hookQuoteIn":172000}]}`},
			chainClassGas{}, six, [2]int64{171_000, 172_000}},
	} {
		for kind, rig := range hookRigs {
			t.Run(c.name+"/"+kind, func(t *testing.T) {
				builtIn(t, c.table)
				r := rig(t, c.settings...)
				c.set(r.chain)
				p := r.refresh(1)
				if c.want == [2]int64{} {
					unserved(t, p, c.name)
					assert.True(t, extraOf(t, p).Idle)
					return
				}
				require.Positive(t, pointsOf(t, p))
				assert.Equal(t, c.want, chargedOf(t, p))
			})
		}
	}
}

// A listing charged by a class figure of its front's config waits for its maker's update as any other: not idle where
// a version the front reads has a figure for its pair, since the pool's own is not read until an answer covers it.
func TestAListingChargedByTheConfigsClassWaitsForItsUpdate(t *testing.T) {
	for _, c := range []struct {
		settings string
		idle     bool
	}{
		{`{}`, true},
		{classFive, false},
		{`{"poolCodeVersions":[6],"classGas":[{"poolCodeVersion":6,"hookBaseIn":151000,"hookQuoteIn":142000}]}`, false},
		{`{"classGas":[{"poolCodeVersion":5,"pastBaseIn":151000,"pastQuoteIn":142000}]}`, true},
	} {
		builtIn(t, chainClassGas{})
		n := builderNode(t, ethChain(), 1234)
		st := newStateServer(t)
		st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{})
		cfg := setFront(t, ethConfig(st.URL), noOwnGas, c.settings)
		got := ethTrack(t, n, cfg, ethListed(t, n, cfg))
		e := extraOf(t, got)
		assert.Zero(t, pointsOf(t, got), c.settings)
		assert.Equal(t, c.idle, e.Idle, c.settings)
		_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got})
		assert.NoError(t, err, "an empty pool")
	}
}
