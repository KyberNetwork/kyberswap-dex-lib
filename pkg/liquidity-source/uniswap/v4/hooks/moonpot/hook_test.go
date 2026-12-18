package moonpot

import (
	"math/rand/v2"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/hooktest"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// hooktest's pool: token0 is currency0, token1 (WETH) is currency1. MPOT is currency1 on Base, so
// these tests treat token1 as MPOT: a token1-in swap is a sale and moves the price up.
const (
	usdc = "0x109ddc73b46b2f8141880a5573d2b0d2acf10b07"
	mpot = "0x4200000000000000000000000000000000000006"
)

func extra(feeBps uint64, sellLimit *uint256.Int) Extra {
	return Extra{Tracked: true, FeeBps: feeBps, TokenIsCurrency0: false, SellLimit: sellLimit}
}

func newSim(t *testing.T, e Extra) *uniswapv4.PoolSimulator {
	return hooktest.NewPoolSimulator(t, HookAddresses[0], e)
}

func quote(t *testing.T, sim *uniswapv4.PoolSimulator, tokenIn, tokenOut string, amountIn *uint256.Int) (
	*pool.CalcAmtOutResult, error) {
	t.Helper()
	return sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: tokenIn, Amount: *amountIn},
		TokenOut:      tokenOut,
	})
}

func TestHookIsRegistered(t *testing.T) {
	t.Parallel()
	hook, ok := uniswapv4.GetHook(HookAddresses[0], &uniswapv4.HookParam{})
	require.True(t, ok)
	require.IsType(t, &Hook{}, hook)
	require.Equal(t, "uniswap-v4-moonpot", hook.GetExchange())
	// 0x...80cc: beforeSwap, afterSwap and both return-delta flags.
	require.True(t, hook.CanBeforeSwap(HookAddresses[0]))
	require.True(t, hook.CanAfterSwap(HookAddresses[0]))
}

// The hook takes feeBps of the output of an exact-in swap, rounded down, in both directions.
func TestFeeOnOutput(t *testing.T) {
	t.Parallel()
	far := maxSqrtPriceLimit
	base, hooked := newSim(t, extra(0, far)), newSim(t, extra(30, far))
	for _, dir := range [][2]string{{usdc, mpot}, {mpot, usdc}} {
		reserves := base.GetReserves()
		idxIn := base.GetTokenIndex(dir[0])
		for _, frac := range []uint64{1e9, 1e6, 1e3, 50} {
			amountIn := new(uint256.Int).Div(new(uint256.Int).Set(&reserves[idxIn]), uint256.NewInt(frac))
			want, err := quote(t, base, dir[0], dir[1], amountIn)
			require.NoError(t, err)
			got, err := quote(t, hooked, dir[0], dir[1], amountIn)
			require.NoError(t, err)

			gross := &want.TokenAmountOut.Amount
			fee := new(uint256.Int).Div(new(uint256.Int).Mul(gross, uint256.NewInt(30)), uBps)
			require.Equal(t, new(uint256.Int).Sub(gross, fee).Dec(), got.TokenAmountOut.Amount.Dec(),
				"%s -> %s, amountIn %s", dir[0], dir[1], amountIn)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	t.Parallel()
	hooktest.RequireRoundTrip(t, newSim(t, extra(30, maxSqrtPriceLimit)))
	hooktest.RequireRoundTrip(t, newSim(t, extra(100, maxSqrtPriceLimit)))
}

// A sale that would move the pool past the sell limit is refused; a smaller one and any buy are quoted.
func TestSellLimit(t *testing.T) {
	t.Parallel()
	probe := newSim(t, extra(30, maxSqrtPriceLimit))
	reserves := probe.GetReserves()
	small := new(uint256.Int).Div(new(uint256.Int).Set(&reserves[1]), uint256.NewInt(1e4))
	large := new(uint256.Int).Div(new(uint256.Int).Set(&reserves[1]), uint256.NewInt(10))

	// Put the sell limit between where the small and the large sale leave the price.
	smallRes, err := quote(t, probe, mpot, usdc, small)
	require.NoError(t, err)
	largeRes, err := quote(t, probe, mpot, usdc, large)
	require.NoError(t, err)
	smallAfter := smallRes.SwapInfo.(uniswapv4.SwapInfo).NextStateSqrtRatioX96
	largeAfter := largeRes.SwapInfo.(uniswapv4.SwapInfo).NextStateSqrtRatioX96
	require.True(t, smallAfter.Lt(largeAfter))
	limit := new(uint256.Int).Add(smallAfter, new(uint256.Int).Rsh(new(uint256.Int).Sub(largeAfter, smallAfter), 1))

	sim := newSim(t, extra(30, limit))
	_, err = quote(t, sim, mpot, usdc, small)
	require.NoError(t, err)
	_, err = quote(t, sim, mpot, usdc, large)
	require.ErrorIs(t, err, ErrBeyondSellLimit)
	_, err = quote(t, sim, usdc, mpot, new(uint256.Int).Set(&reserves[0]).Div(new(uint256.Int).Set(&reserves[0]),
		uint256.NewInt(10)))
	require.NoError(t, err, "a buy is never limited")

	// A pool already at or past the sell limit quotes no sale at all: the reserve pays more.
	_, err = quote(t, newSim(t, extra(30, uint256.NewInt(1))), mpot, usdc, small)
	require.ErrorIs(t, err, ErrBeyondSellLimit)
}

// A sale carries the widest price limit: MoonpotHook reverts PriceLimitTooTight on one tighter than its
// sell limit, as the tick-derived default is. A buy keeps the default.
func TestPriceLimit(t *testing.T) {
	t.Parallel()
	sim := newSim(t, extra(30, uint256.NewInt(1)))

	sale := sim.GetMetaInfo(mpot, usdc).(uniswapv4.PoolMetaInfo)
	require.Equal(t, maxSqrtPriceLimit.Dec(), sale.PriceLimit.Dec())
	require.Empty(t, sale.HookData)

	buy := sim.GetMetaInfo(usdc, mpot).(uniswapv4.PoolMetaInfo)
	require.Equal(t, sim.GetSqrtPriceLimit(true).Dec(), buy.PriceLimit.Dec())

	// With MPOT as currency0 a sale is zeroForOne, and gets the lowest limit.
	h := &Hook{Extra: Extra{Tracked: true, FeeBps: 30, TokenIsCurrency0: true, SellLimit: uint256.NewInt(1)}}
	require.Equal(t, minSqrtPriceLimit.Dec(), h.SqrtPriceLimit(true).Dec())
	require.Nil(t, h.SqrtPriceLimit(false))
}

func TestUntrackedQuotesNothing(t *testing.T) {
	t.Parallel()
	sim := hooktest.NewPoolSimulator(t, HookAddresses[0], Extra{})
	reserves := sim.GetReserves()
	for _, dir := range [][2]string{{usdc, mpot}, {mpot, usdc}} {
		amountIn := new(uint256.Int).Set(&reserves[sim.GetTokenIndex(dir[0])])
		_, err := quote(t, sim, dir[0], dir[1], amountIn.Div(amountIn, uint256.NewInt(1e6)))
		require.ErrorIs(t, err, ErrNotTracked)
	}
	require.Nil(t, (&Hook{}).SqrtPriceLimit(false))
}

// grossFor is the smallest gross output that leaves at least net after the fee.
func TestGrossFor(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	for range 20_000 {
		h := &Hook{Extra: Extra{FeeBps: r.Uint64N(101)}}
		net := uint256.NewInt(r.Uint64N(1 << uint(r.IntN(63))))
		gross := h.grossFor(new(uint256.Int), net)
		var fee, kept uint256.Int
		require.False(t, kept.Sub(gross, h.fee(&fee, gross)).Lt(net), "fee %d net %s gross %s", h.FeeBps, net, gross)
		if !gross.IsZero() {
			prev := new(uint256.Int).SubUint64(gross, 1)
			require.True(t, kept.Sub(prev, h.fee(&fee, prev)).Lt(net), "fee %d net %s gross %s", h.FeeBps, net,
				gross)
		}
	}
}
