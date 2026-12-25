package unipool

import (
	"fmt"
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// ---------------------------------------------------------------------------
// Test helpers / fixtures
// ---------------------------------------------------------------------------

const (
	tokenA = "0x000000000000000000000000000000000000000a"
	tokenB = "0x000000000000000000000000000000000000000b"

	// "non lexico" pair (token0 > token1) to verify we don't assume ordering.
	tokenC = "0x00000000000000000000000000000000000000ff"
	tokenD = "0x0000000000000000000000000000000000000011"
)

// makeExtra builds a default Extra (all VRs == reserves, no fees, no spread
// guard, no borrowed). Tests override fields as needed.
func makeExtra(reserve0, reserve1 *big.Int) Extra {
	return Extra{
		Reserve0:              uint256.MustFromBig(reserve0),
		Reserve1:              uint256.MustFromBig(reserve1),
		VirtualReserve0In:     uint256.MustFromBig(reserve0),
		VirtualReserve0Out:    uint256.MustFromBig(reserve0),
		VirtualReserve1In:     uint256.MustFromBig(reserve1),
		VirtualReserve1Out:    uint256.MustFromBig(reserve1),
		LastUpdateTimestamp:   uint64(time.Now().Unix()),
		PriceDecay:            300,
		FeeLpBps:              0,
		FeePoolBps:            0,
		TotalBorrowed0:        new(uint256.Int),
		TotalBorrowed1:        new(uint256.Int),
		SwapPriceToleranceBps: math.MaxUint16, // disabled
		Lending:               noLoans(),
	}
}

// makePool wraps the entity.Pool boilerplate and instantiates a simulator. An extra without a loan book gets
// noLoans: the deployed pairs below have no liquidation pending at their block, so their swaps do not read it.
func makePool(t *testing.T, token0, token1 string, extra Extra) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(makeEntityPool(t, token0, token1, extra))
	require.NoError(t, err)
	return sim
}

func makeEntityPool(t *testing.T, token0, token1 string, extra Extra) entity.Pool {
	t.Helper()
	if extra.Lending == nil {
		extra.Lending = noLoans()
	}
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)
	return entity.Pool{
		Address:  "0xpool",
		Exchange: "unipool",
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: token0, Swappable: true},
			{Address: token1, Swappable: true},
		},
		Extra: string(extraBytes),
	}
}

// solidityAmountOut ports UniPoolPairSwap.getAmountOut for cross-checking.
//
//	amountInWithFee = amountIn * (BPS - totalFee)
//	amountOut       = (reserveOut * amountInWithFee) / (reserveIn * BPS + amountInWithFee)
func solidityAmountOut(amountIn, reserveIn, reserveOut *big.Int, totalFeeBps uint64) *big.Int {
	bps := big.NewInt(int64(bpsDivisor))
	netBps := new(big.Int).Sub(bps, new(big.Int).SetUint64(totalFeeBps))
	amountInWithFee := new(big.Int).Mul(amountIn, netBps)
	denominator := new(big.Int).Add(new(big.Int).Mul(reserveIn, bps), amountInWithFee)
	if denominator.Sign() == 0 {
		return big.NewInt(0)
	}
	numerator := new(big.Int).Mul(reserveOut, amountInWithFee)
	return new(big.Int).Quo(numerator, denominator)
}

// pow10 returns 10**n as a *big.Int.
func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// ---------------------------------------------------------------------------
// A. CalcAmountOut basique
// ---------------------------------------------------------------------------

func TestCalcAmountOut_A1_Token0ToToken1_EqualReserves(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	// add a small fee so amountOut < amountIn even at equal reserves
	extra.FeeLpBps = 30
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := pow10(16) // 0.01e18
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, res.TokenAmountOut)

	out := res.TokenAmountOut.Amount
	assert.Equal(t, 1, out.Sign(), "amountOut must be > 0")
	assert.True(t, out.Cmp(amountIn) < 0, "amountOut must be < amountIn (fees)")

	// Cross-check against the Solidity formula.
	want := solidityAmountOut(amountIn, r, r, 30)
	assert.Equal(t, 0, out.Cmp(want), "want %s got %s", want, out)

	// Fee is the input the curve does not price: amountIn * 30 / BPS, in the input token.
	assert.Equal(t, tokenA, res.Fee.Token)
	assert.Equal(t, "30000000000000", res.Fee.Amount.String())
	assert.Equal(t, tokenB, res.TokenAmountOut.Token)
	assert.Equal(t, int64(defaultGas), res.Gas)
}

func TestCalcAmountOut_A2_Token1ToToken0_Symmetry(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.FeeLpBps = 30
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := pow10(16)

	res01, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)

	// Fresh sim because UpdateBalance is not called between calls — but reserves
	// are symmetric so the two directions must yield the exact same amountOut.
	sim2 := makePool(t, tokenA, tokenB, extra)
	res10, err := sim2.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenB, Amount: amountIn},
		TokenOut:      tokenA,
	})
	require.NoError(t, err)

	assert.Equal(t, 0, res01.TokenAmountOut.Amount.Cmp(res10.TokenAmountOut.Amount),
		"symmetric reserves must give the same out: 0->1=%s 1->0=%s",
		res01.TokenAmountOut.Amount, res10.TokenAmountOut.Amount)
}

func TestCalcAmountOut_A3_DustAmountIn(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.FeeLpBps = 30
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := big.NewInt(1)
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})

	// With reserve = 1e18 and amountIn = 1, the numerator after the fee bps mul
	// is 9970 while the denominator is ~1e22 -> integer division rounds to 0.
	// The simulator should return ErrInsufficientOutputAmount in that case.
	if err == nil {
		assert.NotNil(t, res)
		assert.Equal(t, 1, res.TokenAmountOut.Amount.Sign())
	} else {
		assert.ErrorIs(t, err, ErrInsufficientOutputAmount)
	}
}

func TestCalcAmountOut_A4_HugeAmountIn(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.FeeLpBps = 30
	sim := makePool(t, tokenA, tokenB, extra)

	// amountIn = 10x reserve — well below uint256 overflow but huge for the curve.
	amountIn := new(big.Int).Mul(r, big.NewInt(10))
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)
	require.NotNil(t, res)

	out := res.TokenAmountOut.Amount
	// amountOut must be strictly less than the (effective) reserveOut.
	assert.True(t, out.Cmp(r) < 0, "amountOut (%s) must stay below reserveOut (%s)", out, r)
	// And clearly close to reserveOut: at 10x reserveIn we expect well over 50%.
	half := new(big.Int).Rsh(r, 1)
	assert.True(t, out.Cmp(half) > 0, "amountOut should be most of reserveOut, got %s", out)
}

// ---------------------------------------------------------------------------
// B. Erreurs attendues
// ---------------------------------------------------------------------------

func TestCalcAmountOut_B1_UnknownTokenIn(t *testing.T) {
	t.Parallel()
	sim := makePool(t, tokenA, tokenB, makeExtra(pow10(18), pow10(18)))
	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0xdeadbeef", Amount: big.NewInt(1)},
		TokenOut:      tokenB,
	})
	assert.ErrorIs(t, err, ErrInvalidToken)
}

func TestCalcAmountOut_B2_UnknownTokenOut(t *testing.T) {
	t.Parallel()
	sim := makePool(t, tokenA, tokenB, makeExtra(pow10(18), pow10(18)))
	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: big.NewInt(1)},
		TokenOut:      "0xdeadbeef",
	})
	assert.ErrorIs(t, err, ErrInvalidToken)
}

func TestCalcAmountOut_B3_ZeroAmountIn(t *testing.T) {
	t.Parallel()
	sim := makePool(t, tokenA, tokenB, makeExtra(pow10(18), pow10(18)))
	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: big.NewInt(0)},
		TokenOut:      tokenB,
	})
	assert.ErrorIs(t, err, ErrInvalidAmountIn)
}

func TestCalcAmountOut_B3b_NegativeAmountIn(t *testing.T) {
	t.Parallel()
	sim := makePool(t, tokenA, tokenB, makeExtra(pow10(18), pow10(18)))
	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: big.NewInt(-1)},
		TokenOut:      tokenB,
	})
	// uint256.FromBig either flags overflow or the Sign() <= 0 branch trips.
	assert.ErrorIs(t, err, ErrInvalidAmountIn)
}

func TestCalcAmountOut_B4_AmountInAboveReserve_GetsCaught(t *testing.T) {
	t.Parallel()
	// amountIn > reserveIn AND most of the output is borrowed. The combination
	// pushes the curve output above the available real cap and must be caught.
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.TotalBorrowed1 = uint256.MustFromBig(new(big.Int).Sub(r, big.NewInt(1))) // cap = 1 wei
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := new(big.Int).Mul(r, big.NewInt(10)) // 10x reserveIn
	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.Error(t, err)
	// Either of the two swap-liquidity error paths is acceptable; both express
	// "trade can't physically settle".
	assert.True(t,
		err == ErrInsufficientSwapLiquidity || err == ErrInsufficientLiquidity,
		"want swap or liquidity error, got %v", err)
}

func TestCalcAmountOut_B5_FeeAtOrAboveBPS(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.FeeLpBps = 6000
	extra.FeePoolBps = 4000 // sum == 10_000 == BPS
	sim := makePool(t, tokenA, tokenB, extra)

	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenOut:      tokenB,
	})
	assert.ErrorIs(t, err, ErrFeeExceedsMax)
}

func TestCalcAmountOut_B5b_FeeWayAboveBPS(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.FeeLpBps = 9000
	extra.FeePoolBps = 9000 // sum > 10_000
	sim := makePool(t, tokenA, tokenB, extra)

	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenOut:      tokenB,
	})
	assert.ErrorIs(t, err, ErrFeeExceedsMax)
}

// ---------------------------------------------------------------------------
// C. Virtual reserve decay (projectVirtualReserves)
// ---------------------------------------------------------------------------

func TestProjectVR_C1_ElapsedZero_ReturnsStored(t *testing.T) {
	t.Parallel()
	r0, r1 := pow10(18), pow10(18)
	extra := makeExtra(r0, r1)
	// stored VRs different from reserves so we can tell them apart
	extra.VirtualReserve0In = uint256.MustFromBig(pow10(20))
	extra.VirtualReserve0Out = uint256.MustFromBig(pow10(19))
	extra.VirtualReserve1In = uint256.MustFromBig(pow10(17))
	extra.VirtualReserve1Out = uint256.MustFromBig(pow10(16))
	extra.LastUpdateTimestamp = uint64(time.Now().Unix()) + 10_000 // in the future
	sim := makePool(t, tokenA, tokenB, extra)

	vr := sim.projectVirtualReserves(uint64(time.Now().Unix()))
	assert.Equal(t, 0, vr[vr0In].ToBig().Cmp(pow10(20)))
	assert.Equal(t, 0, vr[vr0Out].ToBig().Cmp(pow10(19)))
	assert.Equal(t, 0, vr[vr1In].ToBig().Cmp(pow10(17)))
	assert.Equal(t, 0, vr[vr1Out].ToBig().Cmp(pow10(16)))
}

func TestProjectVR_C2_ElapsedExceedsDecay_EqualsReserves(t *testing.T) {
	t.Parallel()
	r0, r1 := pow10(18), new(big.Int).Mul(pow10(18), big.NewInt(2))
	extra := makeExtra(r0, r1)
	extra.VirtualReserve0In = uint256.MustFromBig(pow10(20))
	extra.VirtualReserve0Out = uint256.MustFromBig(pow10(19))
	extra.VirtualReserve1In = uint256.MustFromBig(pow10(17))
	extra.VirtualReserve1Out = uint256.MustFromBig(pow10(16))
	extra.LastUpdateTimestamp = uint64(time.Now().Unix()) - 10_000 // far in the past
	extra.PriceDecay = 300
	sim := makePool(t, tokenA, tokenB, extra)

	vr := sim.projectVirtualReserves(uint64(time.Now().Unix()))
	assert.Equal(t, 0, vr[vr0In].ToBig().Cmp(r0))
	assert.Equal(t, 0, vr[vr0Out].ToBig().Cmp(r0))
	assert.Equal(t, 0, vr[vr1In].ToBig().Cmp(r1))
	assert.Equal(t, 0, vr[vr1Out].ToBig().Cmp(r1))
}

func TestProjectVR_C3_PartialInterpolation(t *testing.T) {
	t.Parallel()
	r0 := big.NewInt(1_000_000)
	r1 := big.NewInt(4_000_000)
	extra := makeExtra(r0, r1)
	extra.VirtualReserve0In = uint256.MustFromBig(big.NewInt(2_000_000))
	extra.VirtualReserve0Out = uint256.MustFromBig(big.NewInt(500_000))
	extra.VirtualReserve1In = uint256.MustFromBig(big.NewInt(8_000_000))
	extra.VirtualReserve1Out = uint256.MustFromBig(big.NewInt(1_000_000))
	extra.PriceDecay = 200
	// Set lastUpdate so that elapsed == 100 at "now".
	now := uint64(time.Now().Unix())
	extra.LastUpdateTimestamp = now - 100
	sim := makePool(t, tokenA, tokenB, extra)

	vr := sim.projectVirtualReserves(now)

	// formula: VR = (stored * (decay-elapsed) + reserve * elapsed) / decay
	// elapsed=100, decay=200, diff=100
	// vr0In = (2_000_000*100 + 1_000_000*100) / 200 = 300_000_000/200 = 1_500_000
	assert.Equal(t, "1500000", vr[vr0In].ToBig().String())
	// vr0Out = (500_000*100 + 1_000_000*100)/200 = 150_000_000/200 = 750_000
	assert.Equal(t, "750000", vr[vr0Out].ToBig().String())
	// vr1In = (8_000_000*100 + 4_000_000*100)/200 = 1_200_000_000/200 = 6_000_000
	assert.Equal(t, "6000000", vr[vr1In].ToBig().String())
	// vr1Out = (1_000_000*100 + 4_000_000*100)/200 = 500_000_000/200 = 2_500_000
	assert.Equal(t, "2500000", vr[vr1Out].ToBig().String())
}

// priceDecay == 0 with positive elapsed mirrors the contract's `elapsed >= decay`
// branch: virtual reserves snap to the real reserves immediately.
func TestProjectVR_C4_DecayZero_Elapsed_SnapsToReal(t *testing.T) {
	t.Parallel()
	r0, r1 := pow10(18), pow10(18)
	extra := makeExtra(r0, r1)
	extra.VirtualReserve0In = uint256.MustFromBig(pow10(20))
	extra.VirtualReserve0Out = uint256.MustFromBig(pow10(19))
	extra.VirtualReserve1In = uint256.MustFromBig(pow10(17))
	extra.VirtualReserve1Out = uint256.MustFromBig(pow10(16))
	extra.LastUpdateTimestamp = uint64(time.Now().Unix()) - 5_000
	extra.PriceDecay = 0
	sim := makePool(t, tokenA, tokenB, extra)

	vr := sim.projectVirtualReserves(uint64(time.Now().Unix()))
	assert.Equal(t, 0, vr[vr0In].ToBig().Cmp(r0))
	assert.Equal(t, 0, vr[vr0Out].ToBig().Cmp(r0))
	assert.Equal(t, 0, vr[vr1In].ToBig().Cmp(r1))
	assert.Equal(t, 0, vr[vr1Out].ToBig().Cmp(r1))
}

// priceDecay == 0 AND elapsed == 0: contract's early-return path takes precedence.
func TestProjectVR_C4b_DecayZero_NoElapsed_KeepsStored(t *testing.T) {
	t.Parallel()
	r0, r1 := pow10(18), pow10(18)
	extra := makeExtra(r0, r1)
	extra.VirtualReserve0In = uint256.MustFromBig(pow10(20))
	extra.VirtualReserve0Out = uint256.MustFromBig(pow10(19))
	extra.VirtualReserve1In = uint256.MustFromBig(pow10(17))
	extra.VirtualReserve1Out = uint256.MustFromBig(pow10(16))
	extra.LastUpdateTimestamp = uint64(time.Now().Unix()) + 10_000 // now <= lastUpdate
	extra.PriceDecay = 0
	sim := makePool(t, tokenA, tokenB, extra)

	vr := sim.projectVirtualReserves(uint64(time.Now().Unix()))
	assert.Equal(t, 0, vr[vr0In].ToBig().Cmp(pow10(20)))
	assert.Equal(t, 0, vr[vr0Out].ToBig().Cmp(pow10(19)))
	assert.Equal(t, 0, vr[vr1In].ToBig().Cmp(pow10(17)))
	assert.Equal(t, 0, vr[vr1Out].ToBig().Cmp(pow10(16)))
}

// ---------------------------------------------------------------------------
// D. Effective reserves (MEV protection)
// ---------------------------------------------------------------------------

func TestEffectiveReserves_D1_VRInAboveReserveIn(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	// Make VR0In strictly larger than reserve0 -> effIn = VR0In (token0 in).
	extra.VirtualReserve0In = uint256.MustFromBig(new(big.Int).Mul(r, big.NewInt(2)))
	// VRs frozen for the test (elapsed=0).
	extra.LastUpdateTimestamp = uint64(time.Now().Unix()) + 10_000
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := pow10(16)
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)

	// Curve uses effIn = 2e18 instead of 1e18, so amountOut must match.
	want := solidityAmountOut(amountIn, new(big.Int).Mul(r, big.NewInt(2)), r, 0)
	assert.Equal(t, 0, res.TokenAmountOut.Amount.Cmp(want),
		"want %s got %s", want, res.TokenAmountOut.Amount)

	// And clearly smaller than a swap done on plain reserves.
	wantPlain := solidityAmountOut(amountIn, r, r, 0)
	assert.True(t, res.TokenAmountOut.Amount.Cmp(wantPlain) < 0)
}

func TestEffectiveReserves_D2_VROutBelowReserveOut(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	// Token0 in, Token1 out: effOut = min(VR1Out, reserve1). Make VR1Out half.
	extra.VirtualReserve1Out = uint256.MustFromBig(new(big.Int).Rsh(r, 1))
	extra.LastUpdateTimestamp = uint64(time.Now().Unix()) + 10_000 // freeze VRs
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := pow10(16)
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)

	half := new(big.Int).Rsh(r, 1)
	want := solidityAmountOut(amountIn, r, half, 0)
	assert.Equal(t, 0, res.TokenAmountOut.Amount.Cmp(want),
		"want %s got %s", want, res.TokenAmountOut.Amount)
}

func TestEffectiveReserves_D3_VREqualsReserve_NoMEVImpact(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r) // all VRs == reserves
	extra.FeeLpBps = 30
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := pow10(16)
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)

	want := solidityAmountOut(amountIn, r, r, 30)
	assert.Equal(t, 0, res.TokenAmountOut.Amount.Cmp(want))
}

// ---------------------------------------------------------------------------
// E. Borrowed cap
// ---------------------------------------------------------------------------

func TestBorrowedCap_E1_AmountOutBelowAvailable_OK(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	// Borrow some of token1: 10% of reserve1.
	extra.TotalBorrowed1 = uint256.MustFromBig(new(big.Int).Div(r, big.NewInt(10)))
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := pow10(16)
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)
	assert.True(t, res.TokenAmountOut.Amount.Sign() > 0)
}

func TestBorrowedCap_E2_AmountOutExceedsCap_Errors(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	// Borrow 99.9999...% of token1 reserve. Any positive output trips the cap.
	extra.TotalBorrowed1 = uint256.MustFromBig(new(big.Int).Sub(r, big.NewInt(1)))
	sim := makePool(t, tokenA, tokenB, extra)

	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenOut:      tokenB,
	})
	assert.ErrorIs(t, err, ErrInsufficientSwapLiquidity)
}

func TestBorrowedCap_E3_BorrowedEqualsReserve_Errors(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.TotalBorrowed1 = uint256.MustFromBig(new(big.Int).Set(r)) // borrowed == reserve
	sim := makePool(t, tokenA, tokenB, extra)

	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenOut:      tokenB,
	})
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
}

func TestBorrowedCap_E3b_BorrowedAboveReserve_Errors(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.TotalBorrowed1 = uint256.MustFromBig(new(big.Int).Add(r, big.NewInt(1)))
	sim := makePool(t, tokenA, tokenB, extra)

	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenOut:      tokenB,
	})
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
}

// ---------------------------------------------------------------------------
// F. validateSpreads
// ---------------------------------------------------------------------------

func TestSpread_F1_DisabledSentinel_NeverErrors(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	// VRs absurdly far from reserves: would normally trip spreads.
	extra.VirtualReserve0In = uint256.MustFromBig(new(big.Int).Mul(r, big.NewInt(1000)))
	extra.VirtualReserve1Out = uint256.MustFromBig(new(big.Int).Div(r, big.NewInt(1000)))
	extra.LastUpdateTimestamp = uint64(time.Now().Unix()) + 10_000 // freeze
	extra.SwapPriceToleranceBps = math.MaxUint16                   // disabled
	sim := makePool(t, tokenA, tokenB, extra)

	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenOut:      tokenB,
	})
	assert.NoError(t, err)
}

func TestSpread_F2_VRsAlignedWithReserves_NoError(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r) // VR_*=reserves
	extra.SwapPriceToleranceBps = 100
	sim := makePool(t, tokenA, tokenB, extra)

	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(15)},
		TokenOut:      tokenB,
	})
	assert.NoError(t, err)
}

func TestSpread_F3_OppositeSideVRFar_TripsSpread(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	// token0 in, token1 out => isToken0Out=false. The spread check reads the
	// OPPOSITE-side VRs: max(reserveOut, vr1In) and min(reserveIn, vr0Out).
	// Inflate vr1In 10x to blow past tolerance. Note vr1In does NOT feed the
	// swap math (effIn uses vr0In, effOut uses vr1Out), so this isolates the
	// spread check.
	extra.VirtualReserve1In = uint256.MustFromBig(new(big.Int).Mul(r, big.NewInt(10)))
	extra.LastUpdateTimestamp = uint64(time.Now().Unix()) + 10_000 // freeze
	extra.SwapPriceToleranceBps = 100                              // 1%
	sim := makePool(t, tokenA, tokenB, extra)

	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenOut:      tokenB,
	})
	assert.ErrorIs(t, err, ErrExcessiveSpread)
}

// TestSpread_F3b_ActiveSideVRNotChecked: the spread guard only checks the side
// opposite to the swap direction. Inflating ONLY the active-side input VR (vr0In
// for a token0-in swap) must NOT trip the guard — it still bends the swap curve
// via effIn, but the opposite-side spread stays within tolerance.
func TestSpread_F3b_ActiveSideVRNotChecked(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.VirtualReserve0In = uint256.MustFromBig(new(big.Int).Mul(r, big.NewInt(2))) // active side only
	extra.LastUpdateTimestamp = uint64(time.Now().Unix()) + 10_000
	extra.SwapPriceToleranceBps = 100
	sim := makePool(t, tokenA, tokenB, extra)

	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(15)},
		TokenOut:      tokenB,
	})
	assert.NoError(t, err)
}

func TestSpread_F4_ToleranceZero_RevertsOnAnySwap(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r) // perfectly aligned reserves & VRs
	extra.SwapPriceToleranceBps = 0
	sim := makePool(t, tokenA, tokenB, extra)

	// Any non-trivial swap makes new reserves drift from the (unchanged) VRs.
	_, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenOut:      tokenB,
	})
	assert.ErrorIs(t, err, ErrExcessiveSpread)
}

// ---------------------------------------------------------------------------
// G. CloneState + UpdateBalance
// ---------------------------------------------------------------------------

func TestCloneState_G1_IndependentReserves(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	sim := makePool(t, tokenA, tokenB, extra)

	cloned := sim.CloneState().(*PoolSimulator)

	// Mutate clone via UpdateBalance, with the swap its CalcAmountOut priced.
	res, err := cloned.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)
	cloned.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: tokenA, Amount: pow10(16)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})

	// Original must be untouched.
	assert.Equal(t, 0, sim.reserve0.ToBig().Cmp(r),
		"original reserve0 mutated: got %s", sim.reserve0.ToBig())
	assert.Equal(t, 0, sim.reserve1.ToBig().Cmp(r),
		"original reserve1 mutated: got %s", sim.reserve1.ToBig())
	// And the parent slice too.
	assert.Equal(t, 0, sim.Info.Reserves[0].ToBig().Cmp(r))
	assert.Equal(t, 0, sim.Info.Reserves[1].ToBig().Cmp(r))

	// Clone must have moved.
	assert.NotEqual(t, 0, cloned.reserve0.ToBig().Cmp(r))
	assert.NotEqual(t, 0, cloned.reserve1.ToBig().Cmp(r))
}

func TestUpdateBalance_G2_PostUpdateAffectsNextCalc(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.FeeLpBps = 30
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := pow10(16)
	res1, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)

	sim.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenAmountOut: pool.TokenAmount{Token: tokenB, Amount: res1.TokenAmountOut.Amount},
		SwapInfo:       res1.SwapInfo,
	})

	// After the swap reserve0 grew and reserve1 shrank.
	assert.True(t, sim.reserve0.ToBig().Cmp(r) > 0)
	assert.True(t, sim.reserve1.ToBig().Cmp(r) < 0)
	// Info.Reserves mirror must follow.
	assert.Equal(t, 0, sim.Info.Reserves[0].ToBig().Cmp(sim.reserve0.ToBig()))
	assert.Equal(t, 0, sim.Info.Reserves[1].ToBig().Cmp(sim.reserve1.ToBig()))

	// Second swap of same amount yields strictly less because reserveIn went up
	// and reserveOut went down.
	res2, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)
	assert.True(t, res2.TokenAmountOut.Amount.Cmp(res1.TokenAmountOut.Amount) < 0,
		"second swap should yield less: r1=%s r2=%s",
		res1.TokenAmountOut.Amount, res2.TokenAmountOut.Amount)
}

func TestUpdateBalance_G2b_UnknownTokenSilentlyIgnored(t *testing.T) {
	t.Parallel()
	r := pow10(18)
	sim := makePool(t, tokenA, tokenB, makeExtra(r, r))
	before0, before1 := new(big.Int).Set(sim.reserve0.ToBig()), new(big.Int).Set(sim.reserve1.ToBig())

	sim.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: "0xdeadbeef", Amount: big.NewInt(1)},
		TokenAmountOut: pool.TokenAmount{Token: tokenB, Amount: big.NewInt(1)},
	})

	assert.Equal(t, 0, sim.reserve0.ToBig().Cmp(before0))
	assert.Equal(t, 0, sim.reserve1.ToBig().Cmp(before1))
}

// ---------------------------------------------------------------------------
// H. JSON round-trip via NewPoolSimulator
// ---------------------------------------------------------------------------

func TestNewPoolSimulator_H1_JSONRoundTrip(t *testing.T) {
	t.Parallel()
	r0 := pow10(18)
	r1 := new(big.Int).Mul(pow10(18), big.NewInt(3))
	extra := Extra{
		Reserve0:              uint256.MustFromBig(r0),
		Reserve1:              uint256.MustFromBig(r1),
		VirtualReserve0In:     uint256.MustFromBig(pow10(20)),
		VirtualReserve0Out:    uint256.MustFromBig(pow10(19)),
		VirtualReserve1In:     uint256.MustFromBig(pow10(17)),
		VirtualReserve1Out:    uint256.MustFromBig(pow10(16)),
		LastUpdateTimestamp:   1_700_000_000,
		PriceDecay:            299,
		FeeLpBps:              30,
		FeePoolBps:            5,
		TotalBorrowed0:        uint256.MustFromBig(pow10(10)),
		TotalBorrowed1:        uint256.MustFromBig(pow10(11)),
		SwapPriceToleranceBps: 250,
		Lending: &Lending{
			BorrowLimitBps: 8500,
			Sides: [2]LendingSide{
				{InterestMultiplier: uint256.MustFromDecimal("1001342267850675928677725418"),
					TotalLoans: uint256.NewInt(1), OptimalPointBps: 9000, InterestRateOptimalBps: 1500,
					InterestRateAddBps: 18500, LowestTick: -3604, Ticks: []Tick{{Tick: -3604, Version: uint256.NewInt(1),
						Loans: uint256.NewInt(1), Amount: uint256.NewInt(85713177678), Shares: uint256.NewInt(99010)}}},
				{LowestTick: noTick},
			},
			Vault: [2]VaultAsset{{}, {TotalBalance: uint256.NewInt(805796183), TotalShares: uint256.NewInt(982241648),
				AaveSupported: true, LiquidityIndex: uint256.MustFromDecimal("1238566814372197739633730527"),
				LiquidityRate: uint256.NewInt(5), AaveUpdatedAt: 1_700_000_000, ScaledBalance: uint256.NewInt(805796183),
				AaveLiquidity: uint256.NewInt(10)}},
		},
	}
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)

	ep := entity.Pool{
		Address:  "0xabc",
		Exchange: "unipool",
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: tokenA, Swappable: true},
			{Address: tokenB, Swappable: true},
		},
		BlockNumber: 42,
		Extra:       string(extraBytes),
	}

	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)

	assert.Equal(t, "0xabc", sim.Info.Address)
	assert.Equal(t, "unipool", sim.Info.Exchange)
	assert.Equal(t, DexType, sim.Info.Type)
	assert.Equal(t, uint64(42), sim.Info.BlockNumber)
	require.Len(t, sim.Info.Tokens, 2)
	assert.Equal(t, tokenA, sim.Info.Tokens[0])
	assert.Equal(t, tokenB, sim.Info.Tokens[1])

	assert.Equal(t, 0, sim.reserve0.ToBig().Cmp(r0))
	assert.Equal(t, 0, sim.reserve1.ToBig().Cmp(r1))
	assert.Equal(t, 0, sim.vr0In.ToBig().Cmp(pow10(20)))
	assert.Equal(t, 0, sim.vr0Out.ToBig().Cmp(pow10(19)))
	assert.Equal(t, 0, sim.vr1In.ToBig().Cmp(pow10(17)))
	assert.Equal(t, 0, sim.vr1Out.ToBig().Cmp(pow10(16)))
	assert.Equal(t, uint64(1_700_000_000), sim.lastUpdateTimestamp)
	assert.Equal(t, uint64(299), sim.priceDecay)
	assert.Equal(t, uint64(30), sim.feeLpBps.Uint64())
	assert.Equal(t, uint64(5), sim.feePoolBps.Uint64())
	assert.Equal(t, 0, sim.totalBorrowed0.ToBig().Cmp(pow10(10)))
	assert.Equal(t, 0, sim.totalBorrowed1.ToBig().Cmp(pow10(11)))
	assert.Equal(t, uint16(250), sim.swapPriceToleranceBps)
	assert.Equal(t, int64(defaultGas), sim.gas)
	assert.Equal(t, uint64(8500), sim.borrowLimitBps)
	assert.Equal(t, "1001342267850675928677725418", sim.side[0].InterestMultiplier.Dec())
	assert.Equal(t, interestParams{9000, 0, 1500, 18500}, sim.side[0].Params)
	assert.Equal(t, []loanTick{{Tick: -3604, Loans: *uint256.NewInt(1), Amount: *uint256.NewInt(85713177678),
		Shares: *uint256.NewInt(99010)}}, sim.side[0].Ticks)
	assert.Equal(t, int16(noTick), sim.side[1].LowestTick)
	assert.Equal(t, vaultAsset{TotalBalance: *uint256.NewInt(805796183), TotalShares: *uint256.NewInt(982241648),
		AaveSupported: true, LiquidityIndex: *uint256.MustFromDecimal("1238566814372197739633730527"),
		LiquidityRate: *uint256.NewInt(5), AaveUpdatedAt: 1_700_000_000, ScaledBalance: *uint256.NewInt(805796183),
		AaveLiquidity: *uint256.NewInt(10)}, sim.vault[1])

	// Info.Reserves are what a swap can take out: the reserves less the borrowed tokens.
	require.Len(t, sim.Info.Reserves, 2)
	assert.Equal(t, new(big.Int).Sub(r0, pow10(10)).String(), sim.Info.Reserves[0].String())
	assert.Equal(t, new(big.Int).Sub(r1, pow10(11)).String(), sim.Info.Reserves[1].String())
}

func TestNewPoolSimulator_H1b_InvalidJSON_Errors(t *testing.T) {
	t.Parallel()
	_, err := NewPoolSimulator(entity.Pool{
		Tokens: []*entity.PoolToken{{Address: tokenA}, {Address: tokenB}},
		Extra:  "not-json",
	})
	assert.Error(t, err)
}

func TestNewPoolSimulator_H1c_NullBigIntsTolerated(t *testing.T) {
	t.Parallel()
	// fromBig() treats nil as zero. Hand-craft a JSON blob where every big.Int
	// field is JSON `null` to verify NewPoolSimulator accepts that.
	extraJSON := `{
		"reserve0": null,
		"reserve1": null,
		"vr0In": null,
		"vr0Out": null,
		"vr1In": null,
		"vr1Out": null,
		"lastUpdateTs": 1700000000,
		"priceDecay": 299,
		"feeLpBps": 0,
		"feePoolBps": 0,
		"totalBorrowed0": null,
		"totalBorrowed1": null,
		"swapPriceToleranceBps": 65535,
		"lending": {
			"sides": [{"interestMultiplier": null, "totalLoans": null, "lowestTick": 32767},
				{"interestMultiplier": null, "totalLoans": null, "lowestTick": 32767}],
			"vault": [{"totalBalance": null, "totalShares": null, "liquidityIndex": null}, {}]
		}
	}`
	sim, err := NewPoolSimulator(entity.Pool{
		Tokens: []*entity.PoolToken{{Address: tokenA}, {Address: tokenB}},
		Type:   DexType,
		Extra:  extraJSON,
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(0), sim.reserve0.Uint64())
	assert.Equal(t, uint64(0), sim.reserve1.Uint64())
	assert.Equal(t, uint64(0), sim.totalBorrowed0.Uint64())
	assert.Equal(t, uint64(0), sim.totalBorrowed1.Uint64())
}

// A pool stored before the tracker read its loan book cannot replay the liquidations of its swaps.
func TestNewPoolSimulator_H1d_LendingStateMissing(t *testing.T) {
	t.Parallel()
	extra := makeExtra(pow10(18), pow10(18))
	extra.Lending = nil
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)
	_, err = NewPoolSimulator(entity.Pool{
		Tokens: []*entity.PoolToken{{Address: tokenA}, {Address: tokenB}},
		Type:   DexType,
		Extra:  string(extraBytes),
	})
	assert.ErrorIs(t, err, ErrLendingStateMissing)
}

// ---------------------------------------------------------------------------
// I. Token mapping symmetry
// ---------------------------------------------------------------------------

func TestTokenMapping_I1_LexicoOrder(t *testing.T) {
	t.Parallel()
	// token0 < token1 (tokenA < tokenB lexically by hex).
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.FeeLpBps = 30
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := pow10(16)
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)
	out01 := res.TokenAmountOut.Amount
	want01 := solidityAmountOut(amountIn, r, r, 30)
	assert.Equal(t, 0, out01.Cmp(want01))
}

func TestTokenMapping_I1b_ReverseOrder(t *testing.T) {
	t.Parallel()
	// token0 > token1 (tokenC = 0x..ff > tokenD = 0x..11).
	r := pow10(18)
	extra := makeExtra(r, r)
	extra.FeeLpBps = 30
	sim := makePool(t, tokenC, tokenD, extra)

	amountIn := pow10(16)

	// Swap "token0" (tokenC) -> "token1" (tokenD): indexIn=0, indexOut=1.
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenC, Amount: amountIn},
		TokenOut:      tokenD,
	})
	require.NoError(t, err)
	want := solidityAmountOut(amountIn, r, r, 30)
	assert.Equal(t, 0, res.TokenAmountOut.Amount.Cmp(want),
		"out != want despite reversed lexico order")

	// And the reverse direction must produce the same number too (symmetric reserves).
	sim2 := makePool(t, tokenC, tokenD, extra)
	res2, err := sim2.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenD, Amount: amountIn},
		TokenOut:      tokenC,
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.TokenAmountOut.Amount.Cmp(res2.TokenAmountOut.Amount))

	// Verify the simulator maps indices the way the entity ordered them
	// (no implicit sort).
	assert.Equal(t, 0, sim.GetTokenIndex(tokenC), "tokenC must remain at index 0")
	assert.Equal(t, 1, sim.GetTokenIndex(tokenD), "tokenD must remain at index 1")
}

// ---------------------------------------------------------------------------
// Misc helpers exercised by the simulator
// ---------------------------------------------------------------------------

func TestHelpers_MaxMin256(t *testing.T) {
	t.Parallel()
	a := uint256.NewInt(10)
	b := uint256.NewInt(20)
	assert.Equal(t, b, max256(a, b))
	assert.Equal(t, b, max256(b, a))
	assert.Equal(t, a, min256(a, b))
	assert.Equal(t, a, min256(b, a))
	// Equal case: max picks `a` (>=), min picks `a` (<=).
	c := uint256.NewInt(10)
	assert.Equal(t, a, max256(a, c))
	assert.Equal(t, a, min256(a, c))
}

func TestHelpers_PoolFeeNetIn(t *testing.T) {
	t.Parallel()
	// UniPoolPairSwap.swap: netAmountIn = amountIn - floor(amountIn * feePoolBps / 10_000). The pool fee
	// is rounded down, so the net input is rounded up when amountIn * feePoolBps is not a multiple of BPS.
	for _, tc := range []struct{ amountIn, feePoolBps, want uint64 }{
		{12_345, 1, 12_344},     // pool fee floor(1.2345) = 1
		{1_000_001, 1, 999_901}, // pool fee floor(100.0001) = 100
		{1_000, 5, 1_000},       // pool fee floor(0.5) = 0
		{10_000, 1, 9_999},      // no remainder: pool fee 1
		{1_000, 0, 1_000},       // zero pool fee
	} {
		got := poolFeeNetIn(new(uint256.Int), uint256.NewInt(tc.amountIn), uint256.NewInt(tc.feePoolBps))
		assert.Equal(t, tc.want, got.Uint64(), "poolFeeNetIn(%d, %d)", tc.amountIn, tc.feePoolBps)
	}
}

func TestHelpers_GetAmountOut_MatchesSolidity(t *testing.T) {
	t.Parallel()
	in := uint256.NewInt(125_224_746)
	rIn := uint256.MustFromDecimal("10089138480746")
	rOut := uint256.MustFromDecimal("10066716097576")
	totalFee := uint256.NewInt(30) // 0.3%

	got := getAmountOut(new(uint256.Int), in, rIn, rOut, totalFee)
	want := solidityAmountOut(in.ToBig(), rIn.ToBig(), rOut.ToBig(), 30)
	assert.Equal(t, 0, got.ToBig().Cmp(want),
		"port mismatch: want %s got %s", want, got.ToBig())
}

// ---------------------------------------------------------------------------
// J. CalcAmountIn (exact-out routing)
// ---------------------------------------------------------------------------

// solidityAmountIn mirrors UniPoolPairSwap.getAmountIn:
//
//	amountIn = ⌈(reserveIn * amountOut * BPS) / ((reserveOut - amountOut) * (BPS - totalFee))⌉
func solidityAmountIn(amountOut, reserveIn, reserveOut *big.Int, totalFeeBps uint64) *big.Int {
	bps := big.NewInt(int64(bpsDivisor))
	num := new(big.Int).Mul(reserveIn, amountOut)
	num.Mul(num, bps)
	den := new(big.Int).Sub(reserveOut, amountOut)
	den.Mul(den, new(big.Int).Sub(bps, new(big.Int).SetUint64(totalFeeBps)))
	if den.Sign() == 0 {
		return big.NewInt(0)
	}
	// ceil division
	one := big.NewInt(1)
	tmp := new(big.Int).Sub(den, one)
	tmp.Add(tmp, num)
	return tmp.Quo(tmp, den)
}

func TestCalcAmountIn_J1_Basic(t *testing.T) {
	t.Parallel()
	r0, r1 := pow10(18), pow10(18)
	extra := makeExtra(r0, r1)
	extra.FeeLpBps = 25
	extra.FeePoolBps = 5
	sim := makePool(t, tokenA, tokenB, extra)

	amountOut := pow10(16) // 0.01 of reserve1
	res, err := sim.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: tokenB, Amount: amountOut},
		TokenIn:        tokenA,
	})
	require.NoError(t, err)
	require.NotNil(t, res)

	// Cross-check against the Solidity formula port.
	expected := solidityAmountIn(amountOut, r0, r1, 30)
	assert.Equal(t, 0, res.TokenAmountIn.Amount.Cmp(expected),
		"want %s got %s", expected, res.TokenAmountIn.Amount)
}

// J2: round-trip — feed CalcAmountOut's result back into CalcAmountIn and
// verify we recover the original amountIn (modulo the +1 wei ceil overhead).
func TestCalcAmountIn_J2_RoundTrip(t *testing.T) {
	t.Parallel()
	r0, r1 := pow10(18), pow10(18)
	extra := makeExtra(r0, r1)
	extra.FeeLpBps = 25
	extra.FeePoolBps = 5
	sim := makePool(t, tokenA, tokenB, extra)

	amountIn := pow10(16)
	out, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenA, Amount: amountIn},
		TokenOut:      tokenB,
	})
	require.NoError(t, err)

	back, err := sim.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: tokenB, Amount: out.TokenAmountOut.Amount},
		TokenIn:        tokenA,
	})
	require.NoError(t, err)

	// Round-trip property: amountOut = floor(f(X)) loses fractional output, so
	// the minimum input ceil(g(amountOut)) needed to PRODUCE that floored
	// output is ≤ the original X. (If amountOut were the exact non-floored
	// value, back would equal X. With floor, back can be at most X, and at
	// least X minus a small wei budget.)
	diff := new(big.Int).Sub(amountIn, back.TokenAmountIn.Amount)
	assert.True(t, diff.Sign() >= 0,
		"back must not exceed amountIn (rounding makes it ≤): diff=%s", diff)
	assert.True(t, diff.Cmp(big.NewInt(2)) <= 0,
		"rounding slack must be tiny: diff=%s", diff)
}

func TestCalcAmountIn_J3_InvalidToken(t *testing.T) {
	t.Parallel()
	sim := makePool(t, tokenA, tokenB, makeExtra(pow10(18), pow10(18)))
	_, err := sim.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0xdeadbeef", Amount: pow10(15)},
		TokenIn:        tokenA,
	})
	require.ErrorIs(t, err, ErrInvalidToken)
}

func TestCalcAmountIn_J4_AmountOutNonPositive(t *testing.T) {
	t.Parallel()
	sim := makePool(t, tokenA, tokenB, makeExtra(pow10(18), pow10(18)))
	_, err := sim.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: tokenB, Amount: big.NewInt(0)},
		TokenIn:        tokenA,
	})
	require.ErrorIs(t, err, ErrInvalidAmountOut)
}

func TestCalcAmountIn_J5_AmountOutAboveEffOut(t *testing.T) {
	t.Parallel()
	r0, r1 := pow10(18), pow10(18)
	sim := makePool(t, tokenA, tokenB, makeExtra(r0, r1))
	// Request the entire reserveOut: must reject (curve asymptotes here).
	_, err := sim.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: tokenB, Amount: r1},
		TokenIn:        tokenA,
	})
	require.ErrorIs(t, err, ErrInsufficientSwapLiquidity)
}

func TestCalcAmountIn_J6_BorrowedCap(t *testing.T) {
	t.Parallel()
	r0, r1 := pow10(18), pow10(18)
	extra := makeExtra(r0, r1)
	// 99% of token1 is locked in loans.
	extra.TotalBorrowed1 = uint256.MustFromBig(new(big.Int).Sub(r1, big.NewInt(100)))
	sim := makePool(t, tokenA, tokenB, extra)

	// Trying to pull out 1000 wei of token1 -> only 100 wei are spendable.
	_, err := sim.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: tokenB, Amount: big.NewInt(1000)},
		TokenIn:        tokenA,
	})
	require.ErrorIs(t, err, ErrInsufficientSwapLiquidity)
}

// ---------------------------------------------------------------------------
// K. Deployed arbitrum pairs, spread guard on (tolerance 1000 bps)
//
// Pair state read on-chain at a block; expected values from the deployed
// pair.swap run on a fork pinned at that block, or from eth_call of
// pair.swap at that block. These tests pin the package clock (nowUnix), so
// they are NOT parallel: parallel tests only resume once they are done.
// ---------------------------------------------------------------------------

const (
	arbEVAddr = "0xe7e7e741c23a4767831a56a8c99f522c5ac1e7e7"

	// arbitrum block timestamps
	arbTsBlock528886340 = 1796053356 // 61 s into the 120 s decay of arbWethUsdt0At528889170
	arbTsBlock528889170 = 1796054122 // the virtual reserves have converged to the reserves
	arbTsBlock528905604 = 1796058654
)

// pinNow makes the simulator read ts as the current time until the test ends.
func pinNow(t *testing.T, ts int64) {
	t.Helper()
	restore := nowUnix
	nowUnix = func() int64 { return ts }
	t.Cleanup(func() { nowUnix = restore })
}

// arbWethUsdt0At528889170 is the WETH/USDT0 pair 0x6ce2b09bb578137130e17a0476a6adcf0ac7b0da as stored from
// block 528886340 to block 528889170: virtual reserves written at 1796053295, priceDecay 120 s.
func arbWethUsdt0At528889170(t *testing.T) *PoolSimulator {
	t.Helper()
	return makePool(t, arbWETHAddr, arbUSDTAddr, arbWethUsdt0ExtraAt528889170())
}

func arbWethUsdt0ExtraAt528889170() Extra {
	return Extra{
		Reserve0:              uint256.MustFromBig(bignumber.NewBig10("1418385710285920848")),
		Reserve1:              uint256.MustFromBig(bignumber.NewBig10("2317628345")),
		VirtualReserve0In:     uint256.MustFromBig(bignumber.NewBig10("1422130292389910008")),
		VirtualReserve0Out:    uint256.MustFromBig(bignumber.NewBig10("1422130292389910008")),
		VirtualReserve1In:     uint256.MustFromBig(bignumber.NewBig10("2311523409")),
		VirtualReserve1Out:    uint256.MustFromBig(bignumber.NewBig10("2311523409")),
		LastUpdateTimestamp:   1796053295,
		PriceDecay:            120,
		FeeLpBps:              4,
		FeePoolBps:            1,
		TotalBorrowed0:        uint256.MustFromBig(bignumber.NewBig10("33975678036858")),
		TotalBorrowed1:        uint256.MustFromBig(bignumber.NewBig10("3590697")),
		SwapPriceToleranceBps: 1000,
		Lending:               noLoans(),
	}
}

func quoteOut(sim *PoolSimulator, tokenIn, tokenOut string, amountIn *big.Int) (*big.Int, error) {
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenOut:      tokenOut,
	})
	if err != nil {
		return nil, err
	}
	return res.TokenAmountOut.Amount, nil
}

func quoteIn(sim *PoolSimulator, tokenIn, tokenOut string, amountOut *big.Int) (*big.Int, error) {
	res, err := sim.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: tokenOut, Amount: amountOut},
		TokenIn:        tokenIn,
	})
	if err != nil {
		return nil, err
	}
	return res.TokenAmountIn.Amount, nil
}

// swapChunk quotes amountIn and applies the quoted swap, as a router does between the chunks of a route
// split over the same pair. It returns the quoted amountOut.
func swapChunk(t *testing.T, sim *PoolSimulator, tokenIn, tokenOut string, amountIn *big.Int) string {
	t.Helper()
	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenOut:      tokenOut,
	})
	require.NoError(t, err)
	sim.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenAmountOut: *res.TokenAmountOut,
		Fee:            *res.Fee,
		SwapInfo:       res.SwapInfo,
	})
	return res.TokenAmountOut.Amount.String()
}

// pairStorage is (reserve0, reserve1, vr0In, vr0Out, vr1In, vr1Out, lastUpdateTimestamp), as the pair stores them.
func pairStorage(sim *PoolSimulator) string {
	return fmt.Sprintf("%s,%s,%s,%s,%s,%s,%d", sim.reserve0.Dec(), sim.reserve1.Dec(),
		sim.vr0In.Dec(), sim.vr0Out.Dec(), sim.vr1In.Dec(), sim.vr1Out.Dec(), sim.lastUpdateTimestamp)
}

// TestUpdateBalance_K1_SplitRouteConvergedState: two swaps through the pair in block 528889170, where the
// virtual reserves have converged to the reserves.
func TestUpdateBalance_K1_SplitRouteConvergedState(t *testing.T) {
	pinNow(t, arbTsBlock528889170)
	weth, usdt0 := arbWETHAddr, arbUSDTAddr
	milliWeth, oneUsdt0 := big.NewInt(1e15), big.NewInt(1e6)

	t.Run("0.001 WETH, then WETH up to the spread limit", func(t *testing.T) {
		sim := arbWethUsdt0At528889170(t)
		require.Equal(t, "1632023", swapChunk(t, sim, weth, usdt0, milliWeth))
		// updateState stored the projected virtual reserves (the reserves); swap moved none of them.
		assert.Equal(t, "1419385610285920848,2315996322,1418385710285920848,1418385710285920848,"+
			"2317628345,2317628345,1796054122", pairStorage(sim))

		out, err := quoteOut(sim, weth, usdt0, bignumber.NewBig10("68250557829682142"))
		require.NoError(t, err)
		assert.Equal(t, "106203811", out.String())
		_, err = quoteOut(sim, weth, usdt0, bignumber.NewBig10("68250557829682143"))
		assert.ErrorIs(t, err, ErrExcessiveSpread)
	})

	t.Run("1 USDT0, then USDT0 up to the spread limit", func(t *testing.T) {
		sim := arbWethUsdt0At528889170(t)
		require.Equal(t, "611429091774224", swapChunk(t, sim, usdt0, weth, oneUsdt0))
		assert.Equal(t, "1417774281194146624,2318628245,1418385710285920848,1418385710285920848,"+
			"2317628345,2317628345,1796054122", pairStorage(sim))

		out, err := quoteOut(sim, usdt0, weth, big.NewInt(112_154_725))
		require.NoError(t, err)
		assert.Equal(t, "65383972201271142", out.String())
		_, err = quoteOut(sim, usdt0, weth, big.NewInt(112_154_726))
		assert.ErrorIs(t, err, ErrExcessiveSpread)
	})

	t.Run("0.001 WETH, then 1 USDT0 back", func(t *testing.T) {
		sim := arbWethUsdt0At528889170(t)
		swapChunk(t, sim, weth, usdt0, milliWeth)
		out, err := quoteOut(sim, usdt0, weth, oneUsdt0)
		require.NoError(t, err)
		assert.Equal(t, "611429091774224", out.String())
	})

	t.Run("1 USDT0, then 0.001 WETH back", func(t *testing.T) {
		sim := arbWethUsdt0At528889170(t)
		swapChunk(t, sim, usdt0, weth, oneUsdt0)
		out, err := quoteOut(sim, weth, usdt0, milliWeth)
		require.NoError(t, err)
		assert.Equal(t, "1632023", out.String())
	})

	t.Run("1% of reserve0 in WETH, twice", func(t *testing.T) {
		sim := arbWethUsdt0At528889170(t)
		amountIn := big.NewInt(14_183_857_102_859_208)
		require.Equal(t, "22935455", swapChunk(t, sim, weth, usdt0, amountIn))
		// vr0In and vr1Out keep the projected values, not the new reserves
		assert.Equal(t, "1432568149003069771,2294692890,1418385710285920848,1418385710285920848,"+
			"2317628345,2317628345,1796054122", pairStorage(sim))
		out, err := quoteOut(sim, weth, usdt0, amountIn)
		require.NoError(t, err)
		assert.Equal(t, "22485872", out.String())
	})

	t.Run("1.03x the single-swap limit in 2, 3 or 4 equal chunks", func(t *testing.T) {
		base := arbWethUsdt0At528889170(t)
		singleMax := bignumber.NewBig10("69250548287283563")
		_, err := quoteOut(base, weth, usdt0, singleMax)
		require.NoError(t, err)
		_, err = quoteOut(base, weth, usdt0, new(big.Int).Add(singleMax, bignumber.One))
		require.ErrorIs(t, err, ErrExcessiveSpread)

		total := new(big.Int).Div(new(big.Int).Mul(singleMax, big.NewInt(103)), big.NewInt(100))
		for n := int64(2); n <= 4; n++ {
			sim := base.CloneState().(*PoolSimulator)
			chunk := new(big.Int).Div(total, big.NewInt(n))
			for range n - 1 {
				swapChunk(t, sim, weth, usdt0, chunk)
			}
			_, err := quoteOut(sim, weth, usdt0, chunk)
			assert.ErrorIs(t, err, ErrExcessiveSpread, "last of %d chunks of %s", n, chunk)
		}

		// the chunks went to clones: the original still quotes its single-swap limit
		_, err = quoteOut(base, weth, usdt0, singleMax)
		assert.NoError(t, err)
	})
}

// TestUpdateBalance_K2_SplitRouteMidDecay: two swaps through the pair in block 528886340, 61 s into the decay
// of its virtual reserves, so the projected virtual reserves differ from both the stored ones and the reserves.
func TestUpdateBalance_K2_SplitRouteMidDecay(t *testing.T) {
	pinNow(t, arbTsBlock528886340)
	weth, usdt0 := arbWETHAddr, arbUSDTAddr

	for _, tc := range []struct {
		name                string
		tokenIn1, tokenOut1 string
		amountIn1, wantOut1 string
		wantStorage         string // pair storage after the first swap
		tokenIn2, tokenOut2 string
		amountIn2, wantOut2 string
	}{
		{
			// effIn = projected vr0In > reserve0 and effOut = projected vr1Out < reserve1: swap moves both
			name:     "1% WETH, then 1% WETH",
			tokenIn1: weth, tokenOut1: usdt0, amountIn1: "14183857102859208", wantOut1: "22876351",
			wantStorage: "1432568149003069771,2294751994,1434409235204197774,1420226796487048851," +
				"2314626751,2291750400,1796053356",
			tokenIn2: weth, tokenOut2: usdt0, amountIn2: "14183857102859208", wantOut2: "22428497",
		},
		{
			// effIn = reserve1 and effOut = reserve0: swap moves no virtual reserve, they keep their projection
			name:     "1% USDT0, then 1% USDT0",
			tokenIn1: usdt0, tokenOut1: weth, amountIn1: "23176283", wantOut1: "14036470380318758",
			wantStorage: "1404349239905602090,2340802311,1420226796487048851,1420226796487048851," +
				"2314626751,2314626751,1796053356",
			tokenIn2: usdt0, tokenOut2: weth, amountIn2: "23176283", wantOut2: "13761326421459755",
		},
		{
			name:     "2% WETH, then 2% USDT0 back",
			tokenIn1: weth, tokenOut1: usdt0, amountIn1: "28367714205718416", wantOut1: "45304936",
			wantStorage: "1446750587720218693,2272323409,1448591673921346696,1420226796487048851," +
				"2314626751,2269321815,1796053356",
			tokenIn2: usdt0, tokenOut2: weth, amountIn2: "46352566", wantOut2: "27869319385574282",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sim := arbWethUsdt0At528889170(t)
			require.Equal(t, tc.wantOut1, swapChunk(t, sim, tc.tokenIn1, tc.tokenOut1, bignumber.NewBig10(tc.amountIn1)))
			assert.Equal(t, tc.wantStorage, pairStorage(sim))
			out, err := quoteOut(sim, tc.tokenIn2, tc.tokenOut2, bignumber.NewBig10(tc.amountIn2))
			require.NoError(t, err)
			assert.Equal(t, tc.wantOut2, out.String())
		})
	}
}

// TestPoolFeeNetIn_K3_SpreadLimitOfThePair: at block 528905604, eth_call of pair.swap reverts with
// UniPoolPairExcessiveSpread at amountIn, while amountIn - 1 with the quoted amountOut passes every check of the
// pair and only fails on the token transfer. A pool fee rounded the wrong way accepts amountIn.
func TestPoolFeeNetIn_K3_SpreadLimitOfThePair(t *testing.T) {
	pinNow(t, arbTsBlock528905604)
	evUsdt0 := makePool(t, arbEVAddr, arbUSDTAddr, Extra{
		Reserve0:              uint256.MustFromBig(bignumber.NewBig10("2951183989588395311760944801")),
		Reserve1:              uint256.MustFromBig(bignumber.NewBig10("452115684484")),
		VirtualReserve0In:     uint256.MustFromBig(bignumber.NewBig10("2948546620142690287830427092")),
		VirtualReserve0Out:    uint256.MustFromBig(bignumber.NewBig10("2948546620142690287830427092")),
		VirtualReserve1In:     uint256.MustFromBig(bignumber.NewBig10("452518466561")),
		VirtualReserve1Out:    uint256.MustFromBig(bignumber.NewBig10("452518466561")),
		LastUpdateTimestamp:   1796047994,
		PriceDecay:            1200,
		FeeLpBps:              40,
		FeePoolBps:            10,
		TotalBorrowed0:        uint256.MustFromBig(bignumber.NewBig10("3420116181327631354856698")),
		TotalBorrowed1:        uint256.MustFromBig(bignumber.NewBig10("329840716163")),
		SwapPriceToleranceBps: 1000,
	})
	wethUsdt0 := makePool(t, arbWETHAddr, arbUSDTAddr, Extra{
		Reserve0:              uint256.MustFromBig(bignumber.NewBig10("1417294190077098257")),
		Reserve1:              uint256.MustFromBig(bignumber.NewBig10("2319420512")),
		VirtualReserve0In:     uint256.MustFromBig(bignumber.NewBig10("1412294690077098257")),
		VirtualReserve0Out:    uint256.MustFromBig(bignumber.NewBig10("1412294690077098257")),
		VirtualReserve1In:     uint256.MustFromBig(bignumber.NewBig10("2327627937")),
		VirtualReserve1Out:    uint256.MustFromBig(bignumber.NewBig10("2327627937")),
		LastUpdateTimestamp:   1796056044,
		PriceDecay:            120,
		FeeLpBps:              4,
		FeePoolBps:            1,
		TotalBorrowed0:        uint256.MustFromBig(bignumber.NewBig10("33975678036858")),
		TotalBorrowed1:        uint256.MustFromBig(bignumber.NewBig10("3590697")),
		SwapPriceToleranceBps: 1000,
	})

	for _, tc := range []struct {
		name              string
		sim               *PoolSimulator
		tokenIn, tokenOut string
		rejectedIn        string
		wantOutBelow      string // amountOut at rejectedIn - 1
	}{
		{"EV -> USDT0", evUsdt0, arbEVAddr, arbUSDTAddr, "144477336768415312784272263", "21000048441"},
		{"USDT0 -> EV", evUsdt0, arbUSDTAddr, arbEVAddr, "22133648812", "137077763200773804249721778"},
		{"WETH -> USDT0", wethUsdt0, arbWETHAddr, arbUSDTAddr, "69197256506182340", "107919235"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rejectedIn := bignumber.NewBig10(tc.rejectedIn)
			_, err := quoteOut(tc.sim, tc.tokenIn, tc.tokenOut, rejectedIn)
			assert.ErrorIs(t, err, ErrExcessiveSpread)
			out, err := quoteOut(tc.sim, tc.tokenIn, tc.tokenOut, new(big.Int).Sub(rejectedIn, bignumber.One))
			require.NoError(t, err)
			assert.Equal(t, tc.wantOutBelow, out.String())
		})
	}

	t.Run("USDT0 -> WETH in two chunks", func(t *testing.T) {
		// the pair credits 50001234 - floor(50001234 * 1 / 10000) = 50001229 USDT0 to reserve1
		sim := wethUsdt0.CloneState().(*PoolSimulator)
		require.Equal(t, "29894117713162291", swapChunk(t, sim, arbUSDTAddr, arbWETHAddr, big.NewInt(50_001_234)))
		assert.Equal(t, "2369416746", sim.reserve1.Dec())
		assert.Equal(t, "1387400072363935966", sim.reserve0.Dec())
		out, err := quoteOut(sim, arbUSDTAddr, arbWETHAddr, big.NewInt(30_000_567))
		require.NoError(t, err)
		assert.Equal(t, "17338475174363636", out.String())
	})
}

// TestCalcAmountIn_K4_SpreadGuard: exact-out quotes on the WETH/USDT0 pair at block 528889170. eth_call of
// pair.swap(amountIn, amountOut) at that block: the accepted pairs pass every check of the pair and only fail
// on the token transfer; the rejected ones revert with UniPoolPairExcessiveSpread.
func TestCalcAmountIn_K4_SpreadGuard(t *testing.T) {
	pinNow(t, arbTsBlock528889170)
	sim := arbWethUsdt0At528889170(t)
	weth, usdt0 := arbWETHAddr, arbUSDTAddr

	for _, tc := range []struct {
		name              string
		tokenIn, tokenOut string
		amountOut         string
		wantIn            string // empty when the pair rejects the swap
		rejectedIn        string // getAmountIn of amountOut, which the pair rejects
	}{
		{name: "107.835848 USDT0", tokenIn: weth, tokenOut: usdt0, amountOut: "107835848", wantIn: "69250547613760684"},
		{name: "107.835849 USDT0", tokenIn: weth, tokenOut: usdt0, amountOut: "107835849", rejectedIn: "69250548287283564"},
		{name: "150 USDT0", tokenIn: weth, tokenOut: usdt0, amountOut: "150000000", rejectedIn: "98201469443892027"},
		{name: "0.065995 WETH", tokenIn: usdt0, tokenOut: weth, amountOut: "65995407047770117", wantIn: "113154716"},
		{name: "0.1 WETH", tokenIn: usdt0, tokenOut: weth, amountOut: "100000000000000000", rejectedIn: "175880831"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			amountIn, err := quoteIn(sim, tc.tokenIn, tc.tokenOut, bignumber.NewBig10(tc.amountOut))
			if tc.wantIn == "" {
				// same error as the exact-in quote of the input the pair rejects
				assert.ErrorIs(t, err, ErrExcessiveSpread)
				_, err = quoteOut(sim, tc.tokenIn, tc.tokenOut, bignumber.NewBig10(tc.rejectedIn))
				assert.ErrorIs(t, err, ErrExcessiveSpread)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantIn, amountIn.String())
		})
	}

	t.Run("round trip up to the spread limit", func(t *testing.T) {
		for _, dir := range []struct {
			tokenIn, tokenOut string
			limitOut          *big.Int // largest amountOut accepted above
		}{
			{weth, usdt0, big.NewInt(107_835_848)},
			{usdt0, weth, bignumber.NewBig10("65995407047770117")},
		} {
			amountsOut := []*big.Int{big.NewInt(1)}
			for k := int64(1); k <= 16; k++ {
				amountsOut = append(amountsOut, new(big.Int).Div(new(big.Int).Mul(dir.limitOut, big.NewInt(k)), big.NewInt(16)))
			}
			for _, amountOut := range amountsOut {
				amountIn, err := quoteIn(sim, dir.tokenIn, dir.tokenOut, amountOut)
				require.NoError(t, err, "CalcAmountIn(%s)", amountOut)
				out, err := quoteOut(sim, dir.tokenIn, dir.tokenOut, amountIn)
				require.NoError(t, err, "CalcAmountOut(CalcAmountIn(%s) = %s)", amountOut, amountIn)
				assert.GreaterOrEqual(t, out.Cmp(amountOut), 0, "CalcAmountOut(%s) = %s < %s", amountIn, out, amountOut)
				// minimal: one unit less does not cover amountOut
				less, err := quoteOut(sim, dir.tokenIn, dir.tokenOut, new(big.Int).Sub(amountIn, bignumber.One))
				assert.True(t, err != nil || less.Cmp(amountOut) < 0,
					"CalcAmountOut(%s - 1) = %s already covers %s", amountIn, less, amountOut)
			}
		}
	})

	t.Run("testutil", func(t *testing.T) {
		testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: sim})
	})
}
