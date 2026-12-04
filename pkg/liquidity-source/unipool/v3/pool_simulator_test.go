package unipoolv3

import (
	"encoding/hex"
	"errors"
	"math/big"
	"reflect"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// pinNow makes the simulator quote at a block timestamp.
func pinNow(t *testing.T, ts uint64) {
	t.Helper()
	old := nowUnix
	nowUnix = func() int64 { return int64(ts) }
	t.Cleanup(func() { nowUnix = old })
}

func amountParams(tokenIn, tokenOut, amount string) pool.CalcAmountOutParams {
	a, _ := new(big.Int).SetString(amount, 10)
	return pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: a}, TokenOut: tokenOut}
}

// Every swap of the fixtures, quoted at its block's timestamp, in its transaction's order: the quote is the pair's
// output to the wei or its revert with the same selector and data, and UpdateBalance leaves the state the pair left,
// field for field, so the next swap of the transaction (a route split over the same pair) is quoted on it. A swap
// the vendored simulator cannot run yet is refused with ErrSwapNotYetSupported, never quoted: there is no third
// outcome.
func TestPoolSimulator_ChainValues(t *testing.T) { //nolint:paralleltest // pins the quote clock
	exact, refusedExact, zeroIn, notSupported, total := 0, 0, 0, 0, 0
	for _, name := range chainFixtures {
		fx := loadChainFixture(t, name)
		base, err := NewPoolSimulator(poolOf(t, fx))
		require.NoError(t, err)
		pre := decodeJSON(t, fx.Pre)
		for _, seq := range fx.Sequences {
			pinNow(t, seq.Timestamp)
			sim := base.CloneState().(*PoolSimulator)
			cur := pre
			for i, a := range seq.Actions {
				total++
				want := seq.Results[i]
				tokenIn, tokenOut := sim.Info.Tokens[0], sim.Info.Tokens[1]
				if a.IsToken0Out {
					tokenIn, tokenOut = tokenOut, tokenIn
				}
				params := amountParams(tokenIn, tokenOut, a.AmountIn)
				res, err := sim.CalcAmountOut(params)
				if a.AmountIn == "0" {
					// the pair's InvalidAmount; the router never quotes a zero input
					require.Equal(t, "UniPoolPairInvalidAmount", want.Revert.Name)
					require.ErrorIs(t, err, ErrInvalidAmountIn)
					zeroIn++
					continue
				}
				if errors.Is(err, ErrSwapNotYetSupported) {
					notSupported++
					break
				}
				if want.Status == "revert" {
					var re *revert.Error
					require.ErrorAs(t, err, &re, "%s %s #%d", name, seq.ID, i)
					assert.Equal(t, want.Revert.Selector, "0x"+hex.EncodeToString(re.Selector[:]), "%s %s #%d", name, seq.ID, i)
					assert.Equal(t, want.Revert.Data, re.DataHex(), "%s %s #%d", name, seq.ID, i)
					refusedExact++
					continue
				}
				require.NoError(t, err, "%s %s #%d", name, seq.ID, i)
				require.Equal(t, want.AmountOut, res.TokenAmountOut.Amount.String(), "%s %s #%d", name, seq.ID, i)
				sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: params.TokenAmountIn,
					TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
				cur = mergePatch(cur, decodeJSON(t, want.Post))
				require.Equal(t, canonical(t, cur), canonical(t, docOf(&sim.state)), "%s %s #%d: state after", name,
					seq.ID, i)
				exact++
			}
		}
	}
	t.Logf("%d swaps reached: %d outputs and states exact, %d refusals exact, %d zero inputs refused, %d sequences refused as not yet supported",
		total, exact, refusedExact, zeroIn, notSupported)
	require.True(t, notSupported == 0 || exact+refusedExact == 0, "a mix of simulated and refused swaps")
}

// UpdateBalance takes the state SwapInfo carries, whole, its transient storage included, and the block time; the
// next quote of the route runs at that time. The SwapInfo's state is copied: a second simulator applying the same
// SwapInfo shares nothing with the first.
func TestPoolSimulator_UpdateBalanceAppliesThePostState(t *testing.T) {
	t.Parallel()
	fx := loadChainFixture(t, "fork_ethereum_flipped_cells.json")
	sim, err := NewPoolSimulator(poolOf(t, fx))
	require.NoError(t, err)
	var post any
	var seqTime uint64
	for _, s := range fx.Sequences {
		if s.Results[0].Status == "ok" {
			post = mergePatch(decodeJSON(t, fx.Pre), decodeJSON(t, s.Results[0].Post))
			seqTime = s.Timestamp
			break
		}
	}
	require.NotNil(t, post)
	postState := stateOfJSON(t, post)
	postState.Tx.Parked = [2]bool{true, false}
	info := &SwapInfo{post: &postState, now: seqTime}

	before := canonical(t, docOf(&sim.state))
	clone := sim.CloneState().(*PoolSimulator)
	clone.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: info})
	assert.Equal(t, canonical(t, post), canonical(t, docOf(&clone.state)))
	assert.Equal(t, postState.Tx, clone.state.Tx, "the transaction's transient storage carries to the next swap")
	assert.Equal(t, seqTime, clone.now(), "the route's next swaps run at the same block time")
	assert.Equal(t, postState.Token[0].BalanceOf.ToBig(), clone.GetReserves()[0])
	assert.Equal(t, before, canonical(t, docOf(&sim.state)), "the original is untouched")

	other := sim.CloneState().(*PoolSimulator)
	other.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: info})
	other.state.Exec[0].Ticks[0].Populated = !other.state.Exec[0].Ticks[0].Populated
	assert.Equal(t, canonical(t, post), canonical(t, docOf(&clone.state)), "two simulators share no tick")

	clone.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: "not a swap info"})
	assert.Equal(t, canonical(t, post), canonical(t, docOf(&clone.state)))
}

// CloneState copies every slice UpdateBalance replaces: the clone equals the original field for field
// (reflect.DeepEqual: an empty grid stays empty, a nil one nil), and writing the clone's grids never reaches the
// original.
func TestPoolSimulator_CloneState(t *testing.T) {
	t.Parallel()
	for _, name := range chainFixtures {
		fx := loadChainFixture(t, name)
		sim, err := NewPoolSimulator(poolOf(t, fx))
		require.NoError(t, err)
		fresh, err := NewPoolSimulator(poolOf(t, fx))
		require.NoError(t, err)
		before := canonical(t, docOf(&sim.state))
		clone := sim.CloneState().(*PoolSimulator)
		require.True(t, sim.SameState(clone), name)
		for side := range 2 {
			for i := range clone.state.Exec[side].Ticks {
				clone.state.Exec[side].Ticks[i].Lent.Bucket.PotNorm.SetUint64(7)
			}
			for i := range clone.state.Loans[side].Ticks {
				clone.state.Loans[side].Ticks[i].Version++
			}
		}
		for i := range clone.state.Cells {
			clone.state.Cells[i].Cell.Generation++
		}
		clone.Info.Reserves[0].SetInt64(1)
		assert.Equal(t, before, canonical(t, docOf(&sim.state)), name)
		assert.True(t, reflect.DeepEqual(fresh.state, sim.state), name)
		assert.NotEqual(t, sim.GetReserves()[0], clone.GetReserves()[0], name)

		// UpdateBalance takes a copy of the state the swap left, equal to it field for field
		post := fresh.state.Clone()
		post.Tx.Parked[1] = true
		applied := sim.CloneState().(*PoolSimulator)
		applied.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: &SwapInfo{post: &post, now: post.ReadAt.Timestamp}})
		assert.True(t, reflect.DeepEqual(post, applied.state), name)
	}

	// a nil grid stays nil and an empty one empty, whichever grid it is
	sim, err := NewPoolSimulator(poolOf(t, loadChainFixture(t, chainFixtures[0])))
	require.NoError(t, err)
	sim.state.Exec[0].Ticks, sim.state.Exec[1].Ticks = nil, []sdk.ExecTick{}
	sim.state.Loans[0].Ticks, sim.state.Loans[1].Ticks = []sdk.LoanTick{}, nil
	sim.state.Cells = []sdk.CellAt{}
	clone := sim.CloneState().(*PoolSimulator)
	require.True(t, sim.SameState(clone))
	assert.Nil(t, clone.state.Exec[0].Ticks)
	assert.NotNil(t, clone.state.Exec[1].Ticks)
	assert.NotNil(t, clone.state.Loans[0].Ticks)
	assert.Nil(t, clone.state.Loans[1].Ticks)
	assert.NotNil(t, clone.state.Cells)
	sim.state.Cells = nil
	assert.Nil(t, sim.CloneState().(*PoolSimulator).state.Cells)
}

func TestPoolSimulator_RefusesBadInput(t *testing.T) {
	t.Parallel()
	fx := loadChainFixture(t, "arbitrum_usdt0_weth_529457618.json")
	sim, err := NewPoolSimulator(poolOf(t, fx))
	require.NoError(t, err)
	t0, t1 := sim.Info.Tokens[0], sim.Info.Tokens[1]
	for _, c := range []struct {
		params pool.CalcAmountOutParams
		want   error
	}{
		{amountParams(t0, t0, "1000"), ErrInvalidToken},
		{amountParams("0x0000000000000000000000000000000000000001", t1, "1000"), ErrInvalidToken},
		{amountParams(t0, t1, "0"), ErrInvalidAmountIn},
		{amountParams(t0, t1, "-1"), ErrInvalidAmountIn},
		{amountParams(t0, t1, "340282366920938463463374607431768211456"), ErrInvalidAmountIn}, // 2^128
	} {
		_, err := sim.CalcAmountOut(c.params)
		assert.ErrorIs(t, err, c.want)
	}
	_, err = sim.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: t1, Amount: big.NewInt(0)},
		TokenIn: t0})
	assert.ErrorIs(t, err, ErrInvalidAmountOut)
}

// smallestInput on a quote with a dust floor (inputs below 100 revert), a price of 3 out per 2 in, and a capacity
// (inputs above 10^6 revert): the smallest input delivering each output; past the capacity, the largest input the
// pair accepts and the output it leaves unfilled.
func TestSmallestInput(t *testing.T) {
	t.Parallel()
	quote := func(in *uint256.Int) (sdk.SwapResult, error) {
		if in.CmpUint64(100) < 0 || in.CmpUint64(1_000_000) > 0 {
			return sdk.SwapResult{}, revert.ErrUniPoolPairInsufficientSwapLiquidity
		}
		var out uint256.Int
		out.Mul(in, uint256.NewInt(3))
		out.Div(&out, uint256.NewInt(2))
		return sdk.SwapResult{AmountOut: out}, nil
	}
	for _, c := range []struct{ want, in, remaining uint64 }{{1, 100, 0}, {150, 100, 0}, {151, 101, 0},
		{152, 102, 0}, {999_999, 666_666, 0}, {1_500_000, 1_000_000, 0}, {1_400_000, 933_334, 0},
		{1_500_001, 1_000_000, 1}, {3_000_017, 1_000_000, 1_500_017}, {1 << 62, 1_000_000, 1<<62 - 1_500_000}} {
		in, res, remaining, err := smallestInput(uint256.NewInt(c.want), quote)
		require.NoError(t, err, c.want)
		assert.Equal(t, c.in, in.Uint64(), c.want)
		assert.Equal(t, c.remaining, remaining.Uint64(), c.want)
		var filled uint256.Int
		filled.Sub(uint256.NewInt(c.want), &remaining)
		assert.False(t, res.AmountOut.Lt(&filled), c.want)
	}

	// no input the pair accepts, or none that delivers anything
	refuseAll := func(*uint256.Int) (sdk.SwapResult, error) {
		return sdk.SwapResult{}, revert.ErrUniPoolPairInsufficientSwapLiquidity
	}
	_, _, _, err := smallestInput(uint256.NewInt(1_000), refuseAll)
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
	deliverNothing := func(in *uint256.Int) (sdk.SwapResult, error) {
		if in.CmpUint64(1_000_000) > 0 {
			return sdk.SwapResult{}, revert.ErrUniPoolPairInsufficientSwapLiquidity
		}
		return sdk.SwapResult{}, nil
	}
	_, _, _, err = smallestInput(uint256.NewInt(1_000), deliverNothing)
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)

	stop := errors.New("not a refusal")
	_, _, _, err = smallestInput(uint256.NewInt(10), func(*uint256.Int) (sdk.SwapResult, error) {
		return sdk.SwapResult{}, stop
	})
	assert.ErrorIs(t, err, stop)
}

// testutil.TestCalcAmountIn on the live states, quoted at their block's timestamp. It needs quotes: until the swap's
// commit is vendored every quote is refused as not yet supported, and the test is skipped saying so.
func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	for _, name := range chainFixtures[:3] {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sim, err := NewPoolSimulator(poolOf(t, loadChainFixture(t, name)))
			require.NoError(t, err)
			sim.quoteAt = sim.state.ReadAt.Timestamp
			_, err = sim.CalcAmountOut(amountParams(sim.Info.Tokens[0], sim.Info.Tokens[1], "1000000"))
			if errors.Is(err, ErrSwapNotYetSupported) {
				t.Skip("every quote is refused until the swap's commit is vendored")
			}
			testutil.TestCalcAmountIn(t, sim)
		})
	}
}

func TestPoolSimulator_GetMetaInfo(t *testing.T) {
	t.Parallel()
	p := poolOf(t, loadChainFixture(t, "ethereum_usdc_usdt_26531378.json"))
	p.BlockNumber = 26531378
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	assert.Equal(t, pool.MetaInfo{BlockNumber: 26531378}, sim.GetMetaInfo("", ""))
}

func BenchmarkCalcAmountOut(b *testing.B) {
	for _, c := range []struct{ name, fixture, amount string }{
		{"curve", "arbitrum_usdt0_weth_529457618.json", "1000000000"},
		{"walls", "ethereum_usdc_usdt_26531378.json", "20000000000"},
	} {
		b.Run(c.name, func(b *testing.B) {
			fx := loadChainFixture(b, c.fixture)
			sim, err := NewPoolSimulator(poolOf(b, fx))
			require.NoError(b, err)
			params := amountParams(sim.Info.Tokens[1], sim.Info.Tokens[0], c.amount)
			b.ReportAllocs()
			for b.Loop() {
				_, _ = sim.CalcAmountOut(params)
			}
		})
	}
}

func BenchmarkCloneState(b *testing.B) {
	sim, err := NewPoolSimulator(poolOf(b, loadChainFixture(b, "ethereum_usdc_usdt_26531378.json")))
	require.NoError(b, err)
	b.ReportAllocs()
	for b.Loop() {
		_ = sim.CloneState()
	}
}

func BenchmarkNewPoolSimulator(b *testing.B) {
	p := poolOf(b, loadChainFixture(b, "ethereum_usdc_usdt_26531378.json"))
	b.ReportAllocs()
	for b.Loop() {
		_, _ = NewPoolSimulator(p)
	}
}
