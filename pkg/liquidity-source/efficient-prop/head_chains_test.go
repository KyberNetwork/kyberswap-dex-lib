package efficientprop

import (
	"context"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// arbHead is an Arbitrum One block and arbParent the number its block.number answered there: Multicall3's
// getBlockNumber at block 530,121,286 answered 26,557,182, Ethereum's (a public node, 4 Dec 2026).
const (
	arbHead   = 530_121_286
	arbParent = 26_557_182
)

// arbChains are the Arbitrum chains this source reads at the head.
var arbChains = []valueobject.ChainID{valueobject.ChainIDArbitrumOne, valueobject.ChainIDRobinhood}

// testArbGas is listing 1's own gas on an Arbitrum chain, where no class was measured.
var testArbGas = ListingGas{Listing: 1, BaseIn: 151_000, QuoteIn: 143_000}

// arbChain is the tracked chain as an Arbitrum chain: its front on the seal clock with 999 ms of age slack (mode 0,
// as its clock() answered on Arbitrum One and Robinhood), its block.number Ethereum's.
func arbChain() *fakeChain {
	chain := trackedChain()
	chain.clockMode, chain.ageSlackMs, chain.parentNumber = clockSeconds, 999, arbParent
	return chain
}

// arbConfig is the test config on chain id: its front names no BaseTime (the seal clock reads none) and, where gas is
// set, gives listing 1 its own figures.
func arbConfig(id valueobject.ChainID, gas *ListingGas) *Config {
	cfg := testConfig()
	cfg.ChainID = id
	cfg.Fronts[0].BaseTime = ""
	if gas != nil {
		cfg.Fronts[0].ListingGas = []ListingGas{*gas}
	}
	return cfg
}

// listedOn is listing 1 as the lister records it under cfg, with the decimals the pool service adds after listing.
func listedOn(t *testing.T, n *node, cfg *Config) entity.Pool {
	t.Helper()
	u, err := NewPoolsListUpdater(cfg, n.client())
	require.NoError(t, err)
	pools, _, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.NotEmpty(t, pools)
	p := pools[0]
	p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6
	return p
}

// On Arbitrum One and Robinhood a contract's block.number is Ethereum's, and so is the block a multicall answers
// beside its calls. The lister and the tracker take the chain's own number from ArbSys in their first multicall and
// pin every later read to it, and each window sample reads ArbSys under its time override: the state's block is the
// chain's, the window is sampled whole (valid to its end, as on Base), and every point is the door's own answer. The
// same node read by Base's rule pins its reads to Ethereum's number, a block of the chain years old.
func TestArbitrumChainsPinEveryReadToTheirOwnBlock(t *testing.T) {
	for _, id := range arbChains {
		chain := arbChain()
		n := chain.node(t, arbHead)
		cfg := arbConfig(id, &testArbGas)
		p := listedOn(t, n, cfg)
		got := trackWith(t, n, p, cfg)
		assert.Equal(t, uint64(arbHead), got.BlockNumber, "chain %d: the state's block is the chain's own", id)

		e := extraOf(t, got)
		assert.Equal(t, uint64(subSecondInclusionAllowance), e.Allowance, "chain %d: blocks under a second apart", id)
		assert.Equal(t, uint64(got.Timestamp)+uint64(maxAge/time.Second)+subSecondInclusionAllowance, e.ValidUntil,
			"chain %d: every sample placed, the window whole", id)
		for dir := range 2 {
			require.NotEmpty(t, e.Ladders[dir], "chain %d, direction %d", id, dir)
			for _, pt := range e.Ladders[dir] {
				want, err := chain.listings[1].sides[dir].quote(pt[0].ToBig())
				require.NoError(t, err)
				assert.Equal(t, want, pt[1].ToBig())
			}
		}

		own := hexutil.EncodeUint64(arbHead)
		samples := 0
		for _, c := range n.calls() {
			if c.tag != "latest" {
				assert.Equal(t, own, c.tag, "chain %d: a read at another block: %s %x", id, c.to, c.data)
			}
			if c.to == arbSys && c.at > n.time {
				samples++
			}
		}
		assert.Positive(t, samples, "chain %d: the window's samples read ArbSys's number", id)
	}

	chain := arbChain()
	n := chain.node(t, arbHead)
	cfg := testConfig()
	_ = listedOn(t, n, cfg)
	parent := 0
	for _, c := range n.calls() {
		if c.tag == hexutil.EncodeUint64(arbParent) {
			parent++
		}
	}
	assert.Positive(t, parent, "read by Base's rule, the reads are pinned to Ethereum's number")
}

// A node that answers no ArbSys number (no Arbitrum chain's, or one that refuses the read) gives the lister and the
// tracker no block: both fail rather than pin their reads to the multicall's number.
func TestArbitrumChainsReadNothingWithoutArbSys(t *testing.T) {
	for _, id := range arbChains {
		chain := arbChain()
		n := chain.node(t, arbHead)
		p := listedOn(t, n, arbConfig(id, &testArbGas))

		chain.parentNumber, n.parent = 0, 0
		u, err := NewPoolsListUpdater(arbConfig(id, &testArbGas), n.client())
		require.NoError(t, err)
		_, _, err = u.GetNewPools(context.Background(), nil)
		assert.ErrorIs(t, err, ErrNoBlockNumber, "chain %d: the lister", id)

		tr, err := NewPoolTracker(arbConfig(id, &testArbGas), n.client())
		require.NoError(t, err)
		_, err = tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		assert.ErrorIs(t, err, ErrNoBlockNumber, "chain %d: the tracker", id)
	}
}

// No class of the storage build was measured on Arbitrum One or Robinhood, so a listing there is quoted only where its
// front's config gives it figures of its own (listingGas): with none it is idle and holds no ladder, and with its own
// the simulator charges them. On Base the same listing is quoted on its class's figure.
func TestArbitrumChainsQuoteOnlyWithGasOfTheirOwn(t *testing.T) {
	for _, id := range arbChains {
		chain := arbChain()
		n := chain.node(t, arbHead)
		cfg := arbConfig(id, nil)
		p := listedOn(t, n, cfg)
		got := trackWith(t, n, p, cfg)
		e := extraOf(t, got)
		assert.Empty(t, e.Ladders[0], "chain %d: no class figure", id)
		assert.Empty(t, e.Ladders[1])
		assert.Nil(t, e.Gas)
		assert.True(t, e.Idle, "chain %d: a reason no new block lifts", id)
		assert.Equal(t, entity.PoolReserves{"0", "0"}, got.Reserves)

		cfg = arbConfig(id, &testArbGas)
		got = trackWith(t, n, p, cfg)
		e = extraOf(t, got)
		require.NotEmpty(t, e.Ladders[0], "chain %d: with its own gas", id)
		require.NotEmpty(t, e.Ladders[1])
		require.NotNil(t, e.Gas)
		assert.Equal(t, [2]int64{testArbGas.BaseIn, testArbGas.QuoteIn}, *e.Gas)
		assert.False(t, e.Idle)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: got, Opts: pool.FactoryOpts{StaleCheck: true}})
		require.NoError(t, err)
		tokens := [2]string{hexutil.Encode(testWETH[:]), hexutil.Encode(testUSDC[:])}
		for dir, want := range [2]int64{testArbGas.BaseIn, testArbGas.QuoteIn} {
			res, err := calc(sim, tokens[dir], tokens[1-dir], e.Ladders[dir][0][0].ToBig(), nil)
			require.NoError(t, err, "chain %d, direction %d", id, dir)
			assert.Equal(t, want, res.Gas, "chain %d, direction %d: the listing's own figure", id, dir)
		}
	}

	chain := trackedChain()
	n := chain.node(t, 1234)
	e := extraOf(t, track(t, n, listed(t, n)))
	require.NotEmpty(t, e.Ladders[0], "Base: the class figure")
	assert.Nil(t, e.Gas)
}
