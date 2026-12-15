package uniswapv4

import (
	"slices"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/few"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// newTokenListsTestPool builds a pool of two of the tokens in can_swap_wrap_test.go (by symbol).
func newTokenListsTestPool(t testing.TB, token0, token1 string) *PoolSimulator {
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  "uniswapV4PoolAddress",
		Exchange: DexType,
		Type:     DexType,
		Reserves: entity.PoolReserves{"1000000000000000000", "1000000000000000000"},
		Tokens: []*entity.PoolToken{
			{Address: tokens[token0].Address, Swappable: true},
			{Address: tokens[token1].Address, Swappable: true},
		},
		StaticExtra: `{"0x0":[false,false],"fee":100,"tS":1,"hooks":"0x0000000000000000000000000000000000000000"}`,
		Extra: `{"liquidity":1000000000000000000,"sqrtPriceX96":79228162514264337593543950336,"tickSpacing":1,"tick":0,` +
			`"ticks":[{"index":-887272,"liquidityGross":1000000000000000000,"liquidityNet":1000000000000000000},` +
			`{"index":887272,"liquidityGross":1000000000000000000,"liquidityNet":-1000000000000000000}]}`,
	}, valueobject.ChainIDEthereum)
	require.NoError(t, err)
	return sim
}

var tokenListsTestPools = [][2]string{{"WETH", "KNC"}, {"UNI", "fwUNI"}, {"fwWETH", "fwUNI"}}

// The cached GetTokens/CanSwapTo/CanSwapFrom must answer exactly what computing them answers, for
// every token: the pool's tokens, the tokens they unwrap to, and unrelated tokens (not cached).
func TestTokenListsMatchComputed(t *testing.T) {
	t.Parallel()
	for _, pair := range tokenListsTestPools {
		sim := newTokenListsTestPool(t, pair[0], pair[1])
		require.Equal(t, sim.computeTokens(), sim.GetTokens(), pair)
		for _, token := range tokens {
			want := sim.computeCanSwapTo(token.Address)
			for _, got := range [][]string{sim.CanSwapTo(token.Address), sim.CanSwapFrom(token.Address)} {
				require.Equal(t, want == nil, got == nil, "%v %s", pair, token.Address)
				require.ElementsMatch(t, want, got, "%v %s", pair, token.Address)
			}
		}
	}
}

// The route finder and finalizer call these for every pool on every hop, so they must not allocate
// for hits (tokens in GetTokens) or misses (unrelated tokens).
func TestTokenListsDoNotAllocate(t *testing.T) {
	const unrelated = "0x000000000000000000000000000000000000dead"
	for _, pair := range tokenListsTestPools {
		sim := newTokenListsTestPool(t, pair[0], pair[1])
		allocs := testing.AllocsPerRun(100, func() {
			for _, token := range sim.GetTokens() {
				_ = sim.CanSwapTo(token)
				_ = sim.CanSwapFrom(token)
			}
			_ = sim.CanSwapTo(unrelated)
			_ = sim.CanSwapFrom(unrelated)
		})
		require.Zero(t, allocs, pair)
	}
}

// TestCanSwapToMapIsComplete guards the invariant that p.canSwapTo[addr] matches
// computeCanSwapTo(addr) on every hit and miss (including Few v1/v2 tokens,
// unrelated tokens, and the nil-map msgpack fallback).
func TestCanSwapToMapIsComplete(t *testing.T) {
	t.Parallel()

	// All 9 known Few v1/v2 token pairs plus unrelated addresses on Ethereum and Base.
	allAddrs := []string{
		tokens["WETH"].Address,
		tokens["fwWETH"].Address,
		tokens["UNI"].Address,
		tokens["fwUNI"].Address,
		tokens["KNC"].Address,
		"0xdac17f958d2ee523a2206206994597c13d831ec7", // USDT
		"0xef87f4608e601e8564800265aee1c1ffadf73283", // fwUSDT
		"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", // USDC
		"0x0492560fa7cfd6a85e50d8be3f77318994f8f429", // fwUSDC
		"0x6b175474e89094c44da98b954eedeac495271d0f", // DAI
		"0x8a6fe57c08c84e0f4ee97aae68a62e820a37d259", // fwDAI
		"0x2260fac5e5542a773aa44fbcfedf7c193bc2c599", // WBTC (v1 + v2)
		"0x2078f336fdd260f708bec4a20c82b063274e1b23", // fwWBTC (v1 + v2)
		"0xcbb7c0000ab88b473b1f5afd9ef808440eed33bf", // cbBTC
		"0xdbf1703e5d29afefbf1bd958ce7a6023c67f3e5d", // fwcbBTC
		"0xcd5fe23c85820f7b72d0926fc9b05b43e359b7ee", // weETH
		"0x9553d5f1f564ede30f5a9f0274cd0af7a00546e7", // fwweETH
		"0x7f39c581f595b53c5cb19bd0b3f8da6c935e2ca0", // wstETH
		"0xb90e63487bc6a4fa3d58f707510dab3c28a63137", // fwwstETH
		"0x912ce59144191c1204e64559fe8253a0e49e6548", // unrelated
		"0x000000000000000000000000000000000000dead", // unrelated
	}

	// Guard wrapper registry bijection in both directions: CanWrap(u) -> w iff IsWrapped(w) -> u,
	// so computeTokens always populates u whenever w is in Info.Tokens.
	for _, chainID := range []valueobject.ChainID{valueobject.ChainIDEthereum, valueobject.ChainIDBase} {
		for wi, wrapper := range tokenWrappers {
			for _, addr := range allAddrs {
				if meta, ok := wrapper.CanWrap(chainID, addr); ok {
					rev, revOK := wrapper.IsWrapped(chainID, meta.GetWrapToken())
					require.True(t, revOK, "wrapper %d chain %d wrap %s missing IsWrapped", wi, chainID, meta.GetWrapToken())
					require.Equal(t, addr, rev.GetUnwrapToken(), "wrapper %d chain %d non-bijective CanWrap for %s", wi, chainID, addr)
				}
				if meta, ok := wrapper.IsWrapped(chainID, addr); ok {
					rev, revOK := wrapper.CanWrap(chainID, meta.GetUnwrapToken())
					require.True(t, revOK, "wrapper %d chain %d unwrap %s missing CanWrap", wi, chainID, meta.GetUnwrapToken())
					require.Equal(t, addr, rev.GetWrapToken(), "wrapper %d chain %d non-bijective IsWrapped for %s", wi, chainID, addr)
				}
			}
		}
	}

	for _, chainID := range []valueobject.ChainID{valueobject.ChainIDEthereum, valueobject.ChainIDBase} {
		for i, t0 := range allAddrs {
			for j, t1 := range allAddrs {
				if i == j {
					continue
				}
				sim, err := NewPoolSimulator(entity.Pool{
					Address:  "uniswapV4PoolAddress",
					Exchange: DexType,
					Type:     DexType,
					Reserves: entity.PoolReserves{"1000000000000000000", "1000000000000000000"},
					Tokens: []*entity.PoolToken{
						{Address: t0, Swappable: true},
						{Address: t1, Swappable: true},
					},
					StaticExtra: `{"0x0":[false,false],"fee":100,"tS":1,"hooks":"0x0000000000000000000000000000000000000000"}`,
					Extra: `{"liquidity":1000000000000000000,"sqrtPriceX96":79228162514264337593543950336,"tickSpacing":1,"tick":0,` +
						`"ticks":[{"index":-887272,"liquidityGross":1000000000000000000,"liquidityNet":1000000000000000000},` +
						`{"index":887272,"liquidityGross":1000000000000000000,"liquidityNet":-1000000000000000000}]}`,
				}, chainID)
				require.NoError(t, err)

				nilSim := *sim
				nilSim.canSwapTo = nil

				for _, q := range allAddrs {
					want := nilSim.computeCanSwapTo(q)
					for _, got := range [][]string{
						sim.CanSwapTo(q),
						sim.CanSwapFrom(q),
						nilSim.CanSwapTo(q),
						nilSim.CanSwapFrom(q),
					} {
						require.Equal(t, len(want) == 0, len(got) == 0, "chain=%d pair=(%s,%s) q=%s", chainID, t0, t1, q)
						require.ElementsMatch(t, want, got, "chain=%d pair=(%s,%s) q=%s", chainID, t0, t1, q)
					}
				}
			}
		}
	}
}

// Regression test: when two wrapper generations map the same underlying token U
// to distinct wrapped tokens W1 and W2 in one pool, building canSwapTo into a
// local map before publishing prevents computeCanSwapTo's recursive CanSwapTo(W)
// call from reading a half-built map and dropping the other wrapped token.
func TestCanSwapToMultipleWrappersSameUnderlying(t *testing.T) {
	t.Parallel()
	const (
		underlying = "0x1111111111111111111111111111111111111111"
		wrap1      = "0x2222222222222222222222222222222222222222"
		wrap2      = "0x3333333333333333333333333333333333333333"
	)
	w1 := few.NewTokenWrapper([]few.TokenInfo{{
		ChainID:            valueobject.ChainIDEthereum,
		UnwrapTokenAddress: underlying,
		FewTokenAddress:    wrap1,
	}})
	w2 := few.NewTokenWrapper([]few.TokenInfo{{
		ChainID:            valueobject.ChainIDEthereum,
		UnwrapTokenAddress: underlying,
		FewTokenAddress:    wrap2,
	}})

	for _, pair := range [][2]string{{wrap1, wrap2}, {wrap2, wrap1}} {
		sim := newTokenListsTestPool(t, "WETH", "KNC")
		sim.Info.Tokens = []string{pair[0], pair[1]}
		sim.tokenWrappers = []ITokenWrapper{w1, w2}
		sim.canSwapTo = nil

		want := sim.computeCanSwapTo(underlying)
		require.ElementsMatch(t, []string{wrap1, wrap2, underlying}, want, "pair=%v", pair)

		// Exercise the exact cache-building method called by newPoolSimulator.
		sim.initTokenLists()

		require.ElementsMatch(t, want, sim.CanSwapTo(underlying), "pair=%v", pair)
		require.ElementsMatch(t, want, sim.CanSwapFrom(underlying), "pair=%v", pair)
		require.Nil(t, sim.CanSwapTo("0x000000000000000000000000000000000000dead"))
	}
}

// A clone, and a clone that has swapped, answer the same as the original.
func TestTokenListsSurviveCloneAndSwap(t *testing.T) {
	t.Parallel()
	sim := newTokenListsTestPool(t, "fwWETH", "fwUNI")
	clone := sim.CloneState().(*PoolSimulator)
	amountIn := pool.TokenAmt{Token: tokens["fwWETH"].Address, Amount: *uint256.NewInt(1e15)}
	res, err := clone.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: amountIn, TokenOut: tokens["fwUNI"].Address})
	require.NoError(t, err)
	clone.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  amountIn,
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	require.Equal(t, sim.GetTokens(), clone.GetTokens())
	for _, token := range sim.GetTokens() {
		require.Equal(t, sim.CanSwapTo(token), clone.CanSwapTo(token))
	}
	require.True(t, slices.Contains(clone.CanSwapFrom(tokens["WETH"].Address), tokens["UNI"].Address))
}

func BenchmarkTokenLists(b *testing.B) {
	const unrelated = "0x000000000000000000000000000000000000dead"
	for _, pair := range [][2]string{{"WETH", "KNC"}, {"fwWETH", "fwUNI"}} {
		sim := newTokenListsTestPool(b, pair[0], pair[1])
		poolTokens := sim.GetTokens()
		b.Run(pair[0]+"-"+pair[1]+"/cached", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = sim.GetTokens()
				for _, token := range poolTokens {
					_ = sim.CanSwapTo(token)
				}
			}
		})
		b.Run(pair[0]+"-"+pair[1]+"/computed", func(b *testing.B) { // what every call cost before the cache
			b.ReportAllocs()
			for b.Loop() {
				_ = sim.computeTokens()
				for _, token := range poolTokens {
					_ = sim.computeCanSwapTo(token)
				}
			}
		})
		b.Run(pair[0]+"-"+pair[1]+"/miss-cached", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = sim.CanSwapTo(unrelated)
			}
		})
		b.Run(pair[0]+"-"+pair[1]+"/miss-computed", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = sim.computeCanSwapTo(unrelated)
			}
		})
	}
}
