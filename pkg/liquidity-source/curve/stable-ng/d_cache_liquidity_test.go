package stableng

import (
	"errors"
	"math/big"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// liquidityQuotes is every liquidity read of s on one random input: virtual price, calc_token_amount both ways
// and calc_withdraw_one_coin for each coin, with their errors.
type liquidityQuotes struct {
	vPrice, vPriceD uint256.Int
	vPriceErr       string
	mint            [2]uint256.Int
	fees            [2][]uint256.Int
	mintErr         [2]string
	dy, dyFee       []uint256.Int
	withdrawErr     []string
}

func quoteLiquidity(s *PoolSimulator, amounts []uint256.Int, burn *uint256.Int) liquidityQuotes {
	var q liquidityQuotes
	q.vPriceErr = errMsg(s.GetVirtualPriceU256(&q.vPrice, &q.vPriceD))
	for k, deposit := range []bool{true, false} {
		q.fees[k] = make([]uint256.Int, s.NumTokens)
		q.mintErr[k] = errMsg(s.CalculateTokenAmountU256(amounts, deposit, &q.mint[k], q.fees[k]))
	}
	q.dy, q.dyFee = make([]uint256.Int, s.NumTokens), make([]uint256.Int, s.NumTokens)
	q.withdrawErr = make([]string, s.NumTokens)
	for i := range s.NumTokens {
		q.withdrawErr[i] = errMsg(s.CalculateWithdrawOneCoinU256(burn, i, &q.dy[i], &q.dyFee[i]))
	}
	return q
}

func randomLiquidityInput(s *PoolSimulator, rng *rand.Rand) ([]uint256.Int, *uint256.Int) {
	amounts := make([]uint256.Int, s.NumTokens)
	for i := range amounts {
		amounts[i].Div(&s.Reserves[i], uint256.NewInt(uint64(3+rng.IntN(1_000_000))))
	}
	burn := new(uint256.Int).Div(&s.LpSupply, uint256.NewInt(uint64(3+rng.IntN(1_000_000))))
	return amounts, burn
}

func requireSameLiquidityQuotes(t *testing.T, s *PoolSimulator, rng *rand.Rand) {
	t.Helper()
	ref := uncached(s)
	for range 4 {
		amounts, burn := randomLiquidityInput(s, rng)
		require.Equal(t, quoteLiquidity(ref, amounts, burn), quoteLiquidity(s, amounts, burn))
	}
}

// The liquidity reads take D0 from the cache and must return exactly what they returned before, through swaps,
// deposits and withdrawals, on clones as on the original.
func TestDCacheLiquidityMatchesUncached(t *testing.T) {
	t.Parallel()
	for _, poolJSON := range dCacheTestPools {
		s := newDCacheTestPool(t, poolJSON, nil)
		rng := rand.New(rand.NewPCG(11, 12))
		for step := range 30 {
			require.True(t, s.dCache.ok, "step %d: cold cache", step)
			requireSameLiquidityQuotes(t, s, rng)
			requireSameQuotes(t, s, rng)
			s = s.CloneState().(*PoolSimulator)
			amounts, burn := randomLiquidityInput(s, rng)
			switch step % 3 {
			case 0:
				var mint uint256.Int
				fees := make([]uint256.Int, s.NumTokens)
				if s.CalculateTokenAmountU256(amounts, true, &mint, fees) == nil {
					require.NoError(t, s.ApplyAddLiquidity(amounts, fees, &mint))
				}
			case 1:
				var dy, dyFee uint256.Int
				i := rng.IntN(s.NumTokens)
				if s.CalculateWithdrawOneCoinU256(burn, i, &dy, &dyFee) == nil {
					require.NoError(t, s.ApplyRemoveLiquidityOneCoinU256(i, burn, &dy, &dyFee))
				}
			default:
				amountIn := pool.TokenAmount{Token: s.Info.Tokens[0],
					Amount: new(big.Int).Div(s.Info.Reserves[0], big.NewInt(int64(20+rng.IntN(1000))))}
				res, err := s.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: amountIn, TokenOut: s.Info.Tokens[1]})
				if err == nil {
					s.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: amountIn, TokenAmountOut: *res.TokenAmountOut,
						Fee: *res.Fee})
				}
			}
		}
	}
}

// The liquidity reads must take D0 from the cache: a planted D shows through each of them. Without the cache they
// solve for D themselves and the planted value changes nothing.
func TestDCacheUsedByLiquidityReads(t *testing.T) {
	t.Parallel()
	s := newDCacheTestPool(t, dCacheTestPools[2], nil)
	amounts, burn := randomLiquidityInput(s, rand.New(rand.NewPCG(1, 1)))
	var vWant, vGot, dWant, dGot, mWant, mGot, dy, dyFee uint256.Int
	fees := make([]uint256.Int, s.NumTokens)
	require.NoError(t, s.GetVirtualPriceU256(&vWant, &dWant))
	require.NoError(t, s.CalculateWithdrawOneCoinU256(burn, 0, &dWant, &dyFee))
	require.NoError(t, s.CalculateTokenAmountU256(amounts, true, &mWant, fees))
	var burnWant uint256.Int
	require.NoError(t, s.CalculateTokenAmountU256(amounts, false, &burnWant, fees))

	d := s.dCache.d
	shift := new(uint256.Int).Div(&d, uint256.NewInt(10_000))
	s.dCache.d.Add(&d, shift) // a larger D0: the virtual price and burns grow
	require.NoError(t, s.GetVirtualPriceU256(&vGot, &dGot))
	require.NotEqual(t, vWant, vGot)
	require.NoError(t, s.CalculateTokenAmountU256(amounts, false, &mGot, fees))
	require.NotEqual(t, burnWant, mGot)

	planted := errors.New("planted")
	s.dCache.err = planted
	require.ErrorIs(t, s.GetVirtualPriceU256(&vGot, &dGot), planted)
	require.ErrorIs(t, s.CalculateWithdrawOneCoinU256(burn, 0, &dy, &dyFee), planted)
	require.ErrorIs(t, s.CalculateTokenAmountU256(amounts, true, &mGot, fees), planted)
	s.dCache.err = nil

	s.dCache.d.Sub(&d, shift) // a smaller D0: deposits mint more, one-coin withdrawals change
	require.NoError(t, s.CalculateWithdrawOneCoinU256(burn, 0, &dy, &dyFee))
	require.NotEqual(t, dWant, dy)
	require.NoError(t, s.CalculateTokenAmountU256(amounts, true, &mGot, fees))
	require.NotEqual(t, mWant, mGot)
}

// A direct reserve write (as stable-meta-ng does on its base pool) must not be served the old D.
func TestDCacheLiquidityIgnoredAfterDirectReserveWrite(t *testing.T) {
	t.Parallel()
	s := newDCacheTestPool(t, dCacheTestPools[2], nil)
	s.Reserves[1].Add(&s.Reserves[1], s.Reserves[1].Clone())
	s.Info.Reserves[1] = s.Reserves[1].ToBig()
	requireCacheMiss(t, s)
	requireSameLiquidityQuotes(t, s, rand.New(rand.NewPCG(9, 9)))
}

// Quotes only read the cache: many goroutines quoting one simulator must race on nothing (run with -race).
func TestDCacheConcurrentReads(t *testing.T) {
	t.Parallel()
	s := newDCacheTestPool(t, dCacheTestPools[1], nil)
	amounts, burn := randomLiquidityInput(s, rand.New(rand.NewPCG(2, 3)))
	want := quoteLiquidity(uncached(s), amounts, burn)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				assert.Equal(t, want, quoteLiquidity(s, amounts, burn))
				c := s.CloneState().(*PoolSimulator)
				assert.Equal(t, want, quoteLiquidity(c, amounts, burn))
			}
		})
	}
	wg.Wait()
}

func BenchmarkLiquidityDCache(b *testing.B) {
	s := newDCacheTestPool(b, dCacheTestPools[2], nil)
	amounts, burn := randomLiquidityInput(s, rand.New(rand.NewPCG(4, 4)))
	for _, c := range []struct {
		name string
		sim  *PoolSimulator
	}{{"cached", s}, {"uncached", uncached(s)}} {
		var v, d, mint, dy, dyFee uint256.Int
		fees := make([]uint256.Int, s.NumTokens)
		b.Run("VirtualPrice/"+c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = c.sim.GetVirtualPriceU256(&v, &d)
			}
		})
		b.Run("TokenAmount/"+c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = c.sim.CalculateTokenAmountU256(amounts, true, &mint, fees)
			}
		})
		b.Run("WithdrawOneCoin/"+c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = c.sim.CalculateWithdrawOneCoinU256(burn, 0, &dy, &dyFee)
			}
		})
	}
}

// currentD serves the cache only for the cached A: D at another A is solved.
func TestDCacheCurrentDOtherAmp(t *testing.T) {
	t.Parallel()
	s := newDCacheTestPool(t, dCacheTestPools[0], nil)
	xp := XpMem(s.Extra.RateMultipliers, s.Reserves)
	amp := new(uint256.Int).Mul(s.Extra.FutureA, uint256.NewInt(3))
	var want, got uint256.Int
	require.NoError(t, s.getD(xp, amp, &want))
	require.NoError(t, s.currentD(xp, amp, &got))
	require.Equal(t, want, got)
}
