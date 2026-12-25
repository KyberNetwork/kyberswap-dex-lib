package unipool

import (
	"math/big"
	"math/rand/v2"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Kyber's conventions on the arbitrum WETH/USD₮0 pair as stored from block 528886340 to block 528889170: its
// virtual reserves were written at 1796053295 and decay over 120 s. Expected amounts come from pair.swap on forks.

// Indexing (StaleCheck false) prices a pool at its snapshot time; route finding at the wall clock (pool.QuoteTime).
// 1% of reserve0 in WETH buys 22876351 USD₮0 61 s into the decay (block 528886340) and 22935455 once the virtual
// reserves have converged (block 528889170).
func TestPoolSimulator_IndexingQuotesAtTheSnapshot(t *testing.T) {
	pinNow(t, arbTsBlock528889170)
	ep := makeEntityPool(t, arbWETHAddr, arbUSDTAddr, arbWethUsdt0ExtraAt528889170())
	ep.Timestamp = arbTsBlock528886340
	factory := pool.FactoryPoolSim(DexType)
	amountIn := big.NewInt(14_183_857_102_859_208)
	for _, tc := range []struct {
		staleCheck bool
		want       string
	}{{false, "22876351"}, {true, "22935455"}} {
		sim, err := factory(pool.FactoryParams{EntityPool: ep, Opts: pool.FactoryOpts{StaleCheck: tc.staleCheck}})
		require.NoError(t, err)
		out, err := quoteOut(sim.(*PoolSimulator), arbWETHAddr, arbUSDTAddr, amountIn)
		require.NoError(t, err)
		assert.Equal(t, tc.want, out.String(), "staleCheck %v", tc.staleCheck)
	}
}

// Kyber reads as a pool's reserves what a swap can take out of it: at block 527135457, 51% of the USD₮0 reserve
// of EV/USD₮0 is lent out. The quotes still price on the whole reserve.
func TestPoolSimulator_ReservesAreSwappable(t *testing.T) {
	pinNow(t, arbTsBlock527135458)
	sim := loadFixture(t, kyberTxFixture)
	assert.Equal(t, []string{"4526241344490742498011451678", "293254339263"},
		[]string{sim.GetReserves()[0].String(), sim.GetReserves()[1].String()})

	// the swap of Kyber tx 0xefa8c0df…: the reserves follow the state the swap and its liquidation leave
	swapChunk(t, sim, arbEVAddr, arbUSDTAddr, bignumber.NewBig10("342465750000000000000000"))
	assert.Equal(t, []string{new(uint256.Int).Sub(sim.reserve0, sim.totalBorrowed0).Dec(),
		new(uint256.Int).Sub(sim.reserve1, sim.totalBorrowed1).Dec()},
		[]string{sim.GetReserves()[0].String(), sim.GetReserves()[1].String()})
}

// UniPoolPairSwap.SwapParams holds uint128 amounts above 0; an input too small to buy 1 wei reverts,
// and wraps pool.ErrSwapAmountBelowMin, on which the router retries a larger amount.
func TestPoolSimulator_SwapAmounts(t *testing.T) {
	pinNow(t, arbTsBlock528889170)
	sim := arbWethUsdt0At528889170(t)
	u128 := new(big.Int).Lsh(big.NewInt(1), 128)
	for _, amount := range []*big.Int{nil, big.NewInt(0), big.NewInt(-1), u128, new(big.Int).Lsh(u128, 127)} {
		_, err := quoteOut(sim, arbWETHAddr, arbUSDTAddr, amount)
		assert.ErrorIs(t, err, ErrInvalidAmountIn, "amountIn %v", amount)
		_, err = quoteIn(sim, arbWETHAddr, arbUSDTAddr, amount)
		assert.ErrorIs(t, err, ErrInvalidAmountOut, "amountOut %v", amount)
	}
	// the largest uint128 the pair takes: refused by its checks, not by the decoding
	_, err := quoteOut(sim, arbWETHAddr, arbUSDTAddr, new(big.Int).Sub(u128, bignumber.One))
	assert.ErrorIs(t, err, ErrInsufficientSwapLiquidity)

	_, err = quoteOut(sim, arbWETHAddr, arbUSDTAddr, big.NewInt(1))
	assert.ErrorIs(t, err, ErrInsufficientOutputAmount)
	assert.ErrorIs(t, err, pool.ErrSwapAmountBelowMin)
}

// Fee is the input the curve does not price, amountIn * (feeLpBps + feePoolBps) / BPS, in the input token.
func TestPoolSimulator_Fee(t *testing.T) {
	pinNow(t, arbTsBlock528889170)
	sim := arbWethUsdt0At528889170(t)
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: arbWETHAddr, Amount: big.NewInt(1e15)}, TokenOut: arbUSDTAddr})
	require.NoError(t, err)
	assert.Equal(t, pool.TokenAmount{Token: arbWETHAddr, Amount: big.NewInt(5e11)}, *res.Fee)

	in, err := sim.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: arbWETHAddr, Amount: big.NewInt(1e15)}, TokenIn: arbUSDTAddr})
	require.NoError(t, err)
	fee := new(big.Int).Div(new(big.Int).Mul(in.TokenAmountIn.Amount, big.NewInt(5)), big.NewInt(bpsDivisor))
	assert.Equal(t, pool.TokenAmount{Token: arbUSDTAddr, Amount: fee}, *in.Fee)
}

// UpdateBalance applies only a SwapInfo of this simulator's CalcAmountOut: without one, or with nil amounts, it
// leaves the state as it was.
func TestPoolSimulator_UpdateBalanceWithoutSwapInfo(t *testing.T) {
	pinNow(t, arbTsBlock528889170)
	sim := arbWethUsdt0At528889170(t)
	before := pairStorage(sim)
	for _, params := range []testutil.UpdateBalanceParams{
		{TokenAmountIn: pool.TokenAmount{Token: arbWETHAddr}, TokenAmountOut: pool.TokenAmount{Token: arbUSDTAddr}},
		{TokenAmountIn: pool.TokenAmount{Token: arbWETHAddr}, TokenAmountOut: pool.TokenAmount{Token: arbUSDTAddr},
			SwapInfo: (*SwapInfo)(nil)},
		{TokenAmountIn: pool.TokenAmount{Token: arbWETHAddr}, TokenAmountOut: pool.TokenAmount{Token: arbUSDTAddr},
			SwapInfo: &SwapInfo{}},
	} {
		require.NotPanics(t, func() { sim.UpdateBalance(params) })
		assert.Equal(t, before, pairStorage(sim))
	}
}

// getAmountOut is fullMulDivChecked over the uint128 domain of SwapParams and the reserves: its product of up to
// 2^269 takes the 512-bit path instead of wrapping.
func TestHelpers_GetAmountOut_Uint128Domain(t *testing.T) {
	t.Parallel()
	u128 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
	for _, tc := range []struct{ amountIn, reserveIn, reserveOut *big.Int }{
		{u128, u128, u128},
		{u128, big.NewInt(1), u128},
		{new(big.Int).Lsh(big.NewInt(1), 115), new(big.Int).Lsh(big.NewInt(1), 127), u128},
	} {
		for _, fee := range []uint64{0, 5, 50} {
			got := getAmountOut(new(uint256.Int), uint256.MustFromBig(tc.amountIn), uint256.MustFromBig(tc.reserveIn),
				uint256.MustFromBig(tc.reserveOut), uint256.NewInt(fee))
			want := solidityAmountOut(tc.amountIn, tc.reserveIn, tc.reserveOut, fee)
			assert.Equal(t, want.String(), got.Dec(), "%v fee %d", tc, fee)
		}
	}
}

// getAmountInRoundUp is the ceiling of the exact quotient over the uint128 domain, at its bounds and on random
// operands, and 0 where that quotient does not fit 256 bits or amountOut >= reserveOut.
func TestHelpers_GetAmountIn_Uint128Domain(t *testing.T) {
	t.Parallel()
	u128 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
	two256 := new(big.Int).Lsh(big.NewInt(1), 256)
	check := func(amountOut, reserveIn, reserveOut *big.Int, fee uint64) {
		t.Helper()
		want := big.NewInt(0)
		if reserveOut.Cmp(amountOut) > 0 {
			want = solidityAmountIn(amountOut, reserveIn, reserveOut, fee)
			if want.Cmp(two256) >= 0 {
				want.SetInt64(0)
			}
		}
		got := getAmountInRoundUp(new(uint256.Int), uint256.MustFromBig(amountOut), uint256.MustFromBig(reserveIn),
			uint256.MustFromBig(reserveOut), uint256.NewInt(fee))
		require.Equal(t, want.String(), got.Dec(), "out %s in %s reserveOut %s fee %d", amountOut, reserveIn,
			reserveOut, fee)
	}
	one := big.NewInt(1)
	uMinus1 := new(big.Int).Sub(u128, one)
	for _, fee := range []uint64{0, 30, bpsDivisor - 1} {
		check(uMinus1, u128, u128, fee) // the largest quotient: past 2^256 unless the fee is 0
		check(one, u128, u128, fee)
		check(uMinus1, one, u128, fee)
		check(one, one, big.NewInt(2), fee)
		check(u128, u128, u128, fee) // amountOut = reserveOut
		check(big.NewInt(0), u128, u128, fee)
		check(big.NewInt(0), big.NewInt(0), one, fee)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	random := func() *big.Int {
		v := new(big.Int).SetUint64(rng.Uint64())
		v.Lsh(v, 64).Or(v, new(big.Int).SetUint64(rng.Uint64()))
		return v.Rsh(v, uint(rng.IntN(128)))
	}
	for range 2000 {
		check(random(), random(), random(), uint64(rng.IntN(bpsDivisor)))
	}
}

// The pair stores its reserves, virtual reserves and totalBorrowed as uint128: a pool outside that range is not
// one the pair can hold, and the simulator's math relies on the bound.
func TestNewPoolSimulator_StorageIsUint128(t *testing.T) {
	t.Parallel()
	u128 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
	_, err := NewPoolSimulator(makeEntityPool(t, tokenA, tokenB, makeExtra(u128, u128)))
	require.NoError(t, err)
	for name, set := range map[string]func(*Extra, *big.Int){
		"reserve0":       func(e *Extra, v *big.Int) { e.Reserve0 = uint256.MustFromBig(v) },
		"reserve1":       func(e *Extra, v *big.Int) { e.Reserve1 = uint256.MustFromBig(v) },
		"vr0In":          func(e *Extra, v *big.Int) { e.VirtualReserve0In = uint256.MustFromBig(v) },
		"vr0Out":         func(e *Extra, v *big.Int) { e.VirtualReserve0Out = uint256.MustFromBig(v) },
		"vr1In":          func(e *Extra, v *big.Int) { e.VirtualReserve1In = uint256.MustFromBig(v) },
		"vr1Out":         func(e *Extra, v *big.Int) { e.VirtualReserve1Out = uint256.MustFromBig(v) },
		"totalBorrowed0": func(e *Extra, v *big.Int) { e.TotalBorrowed0 = uint256.MustFromBig(v) },
		"totalBorrowed1": func(e *Extra, v *big.Int) { e.TotalBorrowed1 = uint256.MustFromBig(v) },
	} {
		for _, v := range []*big.Int{new(big.Int).Add(u128, big.NewInt(1)), big.NewInt(-1)} {
			extra := makeExtra(u128, u128)
			set(&extra, v)
			_, err := NewPoolSimulator(makeEntityPool(t, tokenA, tokenB, extra))
			assert.ErrorIs(t, err, ErrInvalidReserve, "%s = %s", name, v)
		}
	}
}

// _validateSpreads multiplies with Solidity 0.8 checks: abs * BPS or tolerance * comp past 2^256 reverts.
func TestHelpers_ValidateSpreads_CheckedProducts(t *testing.T) {
	t.Parallel()
	u128 := new(uint256.Int).Sub(new(uint256.Int).Lsh(uint256.NewInt(1), 128), uint256.NewInt(1))
	one := uint256.NewInt(1)
	// token1 out: max = max(newReserveOut, vr1In) = 2^128-1, min = min(newReserveIn, vr0Out) = 1
	sim := &PoolSimulator{swapPriceToleranceBps: 1000}
	assert.ErrorIs(t, sim.validateSpreads(false, u128, one, u128, one, u128, u128), errArithmetic,
		"abs * BPS overflows")
	// comp = min(in * max, out * min) near 2^256 with abs small: tolerance * comp overflows
	sim.swapPriceToleranceBps = 2
	assert.ErrorIs(t, sim.validateSpreads(false, u128, u128, u128, u128, u128, u128), errArithmetic,
		"tolerance * comp overflows")
	sim.swapPriceToleranceBps = 1
	assert.NoError(t, sim.validateSpreads(false, u128, u128, u128, u128, u128, u128))
}
