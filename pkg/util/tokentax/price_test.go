package tokentax

import (
	"errors"
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// The pricing wrappers around a stand-in for a pool's untaxed quote.
var (
	sellTaxedA = NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xa", SellTaxBps: uint256.NewInt(9000)})
	buyTaxedB  = NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xb", BuyTaxBps: uint256.NewInt(100)})
)

func outQuote(out, remaining *big.Int) func(pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return func(p pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		return &pool.CalcAmountOutResult{TokenAmountOut: &pool.TokenAmount{Token: p.TokenOut, Amount: new(big.Int).Set(out)},
			RemainingTokenAmountIn: &pool.TokenAmount{Token: p.TokenAmountIn.Token, Amount: remaining}}, nil
	}
}

func inQuote(in, remaining *big.Int) func(pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	return func(p pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
		return &pool.CalcAmountInResult{TokenAmountIn: &pool.TokenAmount{Token: p.TokenIn, Amount: new(big.Int).Set(in)},
			RemainingTokenAmountOut: &pool.TokenAmount{Token: p.TokenAmountOut.Token, Amount: remaining}}, nil
	}
}

func sell(amount int64) pool.CalcAmountOutParams {
	return pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "0xa", Amount: big.NewInt(amount)}, TokenOut: "0xb"}
}

func buy(amount int64) pool.CalcAmountInParams {
	return pool.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: "0xb", Amount: big.NewInt(amount)}, TokenIn: "0xa"}
}

// The quote gets the input less the sell tax; the swapper gets the output less the buy tax; Taxed
// carries what moves at the pool. The caller's amount is not touched.
func TestCalcAmountOut(t *testing.T) {
	t.Parallel()
	param := sell(1_000_000)
	var seen *big.Int
	res, taxed, err := CalcAmountOut(sellTaxedA, param, func(p pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		seen = p.TokenAmountIn.Amount
		return outQuote(big.NewInt(777), nil)(p)
	})
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(100_000), seen)
	assert.Equal(t, big.NewInt(777), res.TokenAmountOut.Amount)
	assert.Equal(t, Taxed{EffectiveAmountIn: uint256.NewInt(100_000), GrossAmountOut: uint256.NewInt(777)}, taxed)
	assert.Equal(t, big.NewInt(1_000_000), param.TokenAmountIn.Amount)

	res, taxed, err = CalcAmountOut(buyTaxedB, sell(1000), outQuote(big.NewInt(10_000), nil))
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(9900), res.TokenAmountOut.Amount)
	assert.Equal(t, uint256.NewInt(10_000), taxed.GrossAmountOut)
}

// A swap neither side of which is taxed is the quote's, untouched, partial fill included.
func TestUntaxedPassesThrough(t *testing.T) {
	t.Parallel()
	for _, h := range []Handler{{}, NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xc", SellTaxBps: uint256.NewInt(500)})} {
		res, taxed, err := CalcAmountOut(h, sell(1000), outQuote(big.NewInt(500), big.NewInt(1)))
		require.NoError(t, err)
		assert.Equal(t, big.NewInt(500), res.TokenAmountOut.Amount)
		assert.Equal(t, big.NewInt(1), res.RemainingTokenAmountIn.Amount)
		assert.Equal(t, Taxed{}, taxed)

		resIn, taxed, err := CalcAmountIn(h, buy(500), inQuote(big.NewInt(1000), big.NewInt(1)))
		require.NoError(t, err)
		assert.Equal(t, big.NewInt(1000), resIn.TokenAmountIn.Amount)
		assert.Equal(t, big.NewInt(1), resIn.RemainingTokenAmountOut.Amount)
		assert.Equal(t, Taxed{}, taxed)
	}
}

// cappedOut and cappedIn are a pool trading 1:1 up to filled a side; exact-in it refuses an amount of 1.
func cappedOut(filled int64) func(pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return func(p pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		in := p.TokenAmountIn.Amount.Int64()
		if in <= 1 {
			return nil, errTooSmall
		}
		return outQuote(big.NewInt(min(in, filled)), big.NewInt(max(in-filled, 0)))(p)
	}
}

func cappedIn(filled int64) func(pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	return func(p pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
		out := p.TokenAmountOut.Amount.Int64()
		return inQuote(big.NewInt(min(out, filled)), big.NewInt(max(out-filled, 0)))(p)
	}
}

var errTooSmall = errors.New("too small")

// A taxed swap the pool fills in part is priced with its tax on the part filled, what is left over or
// unfilled in the swapper's amounts; what exact-out asks for, exact-in gives.
func TestTaxedPartialFill(t *testing.T) {
	t.Parallel()
	sell10 := NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xa", SellTaxBps: uint256.NewInt(1000)})
	buy10 := NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xb", BuyTaxBps: uint256.NewInt(1000)})
	for name, tc := range map[string]struct {
		h                         Handler
		in, wantOut, wantLeft     int64 // exact-in
		out, wantIn, wantUnfilled int64 // exact-out
		effective, gross          int64 // what the pool moves, both ways
	}{
		// 1111 in delivers 1111-111 = 1000, the pool's fill; 1110 delivers 999.
		"sell taxed": {sell10, 2000, 1000, 889, 1100, 1111, 100, 1000, 1000},
		"buy taxed":  {buy10, 2000, 900, 1000, 950, 1000, 50, 1000, 1000},
	} {
		res, taxed, err := CalcAmountOut(tc.h, sell(tc.in), cappedOut(1000))
		require.NoError(t, err, name)
		assert.Equal(t, big.NewInt(tc.wantOut), res.TokenAmountOut.Amount, name)
		assert.Equal(t, big.NewInt(tc.wantLeft), res.RemainingTokenAmountIn.Amount, name)
		assert.Equal(t, Taxed{EffectiveAmountIn: uint256.NewInt(uint64(tc.effective)), GrossAmountOut: uint256.NewInt(uint64(tc.gross))}, taxed, name)

		resIn, taxed, err := CalcAmountIn(tc.h, buy(tc.out), cappedIn(1000))
		require.NoError(t, err, name)
		assert.Equal(t, big.NewInt(tc.wantIn), resIn.TokenAmountIn.Amount, name)
		assert.Equal(t, big.NewInt(tc.wantUnfilled), resIn.RemainingTokenAmountOut.Amount, name)
		assert.Equal(t, Taxed{EffectiveAmountIn: uint256.NewInt(uint64(tc.effective)), GrossAmountOut: uint256.NewInt(uint64(tc.gross))}, taxed, name)

		back, _, err := CalcAmountOut(tc.h, sell(tc.wantIn), cappedOut(1000))
		require.NoError(t, err, name)
		assert.Equal(t, big.NewInt(tc.out-tc.wantUnfilled), back.TokenAmountOut.Amount, "%s: the round trip", name)
		assert.Zero(t, back.RemainingTokenAmountIn.Amount.Sign(), name)
	}

	// a remainder past what was asked of the pool, in units of its own: never an error
	res, taxed, err := CalcAmountOut(sell10, sell(1000), outQuote(big.NewInt(5), big.NewInt(900)))
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(900), res.RemainingTokenAmountIn.Amount)
	assert.Equal(t, Taxed{EffectiveAmountIn: uint256.NewInt(900), GrossAmountOut: uint256.NewInt(5)}, taxed)
	resIn, taxed, err := CalcAmountIn(buy10, buy(900), inQuote(big.NewInt(5), big.NewInt(1001)))
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(1001), resIn.RemainingTokenAmountOut.Amount)
	assert.Equal(t, Taxed{EffectiveAmountIn: uint256.NewInt(5), GrossAmountOut: uint256.NewInt(999)}, taxed)
}

// What the pool refuses of what the sell tax leaves is the pool's error, as the swap would give nothing.
func TestTaxedPoolErrorStands(t *testing.T) {
	t.Parallel()
	_, _, err := CalcAmountOut(sellTaxedA, sell(2), cappedOut(1000)) // 90%: 1 of 2 arrives
	assert.ErrorIs(t, err, errTooSmall)
}

// Under a heavy sell tax the input can exceed 2^128 while what the pool is credited stays small:
// exact-out returns the least such input, and exact-in takes it back to the same credit.
func TestHeavyTaxRoundTrip(t *testing.T) {
	t.Parallel()
	credited := new(big.Int).Lsh(big.NewInt(1), 126)
	res, taxed, err := CalcAmountIn(sellTaxedA, buy(500), inQuote(credited, nil))
	require.NoError(t, err)
	assert.Equal(t, uint256.MustFromBig(credited), taxed.EffectiveAmountIn)
	amountIn := res.TokenAmountIn.Amount
	assert.Greater(t, amountIn.BitLen(), 128)

	var seen *big.Int
	param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "0xa", Amount: amountIn}, TokenOut: "0xb"}
	_, _, err = CalcAmountOut(sellTaxedA, param, func(p pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		seen = p.TokenAmountIn.Amount
		return outQuote(big.NewInt(500), nil)(p)
	})
	require.NoError(t, err)
	assert.Equal(t, credited, seen)

	less := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "0xa",
		Amount: new(big.Int).Sub(amountIn, big.NewInt(1))}, TokenOut: "0xb"}
	_, _, err = CalcAmountOut(sellTaxedA, less, func(p pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		seen = p.TokenAmountIn.Amount
		return outQuote(big.NewInt(500), nil)(p)
	})
	require.NoError(t, err)
	assert.Equal(t, -1, seen.Cmp(credited), "a wei less credits less: the input is the least")
}

// A stored 100% tax is quoted untaxed. The least amount a tax leaves is never zero, and a gross-up
// past uint256 is an error, never a MaxUint256 amount handed on.
func TestFullAndHeavyTax(t *testing.T) {
	t.Parallel()
	full := NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xa", SellTaxBps: uint256.NewInt(10000)})
	res, taxed, err := CalcAmountOut(full, sell(1000), outQuote(big.NewInt(7), nil))
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(7), res.TokenAmountOut.Amount)
	assert.Equal(t, Taxed{}, taxed)
	resIn, _, err := CalcAmountIn(full, buy(1), inQuote(big.NewInt(7), nil))
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(7), resIn.TokenAmountIn.Amount)

	heavy := NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xa", SellTaxBps: uint256.NewInt(9999)})
	_, taxed, err = CalcAmountOut(heavy, sell(1), outQuote(big.NewInt(7), nil))
	require.NoError(t, err)
	assert.Equal(t, uint256.NewInt(1), taxed.EffectiveAmountIn)

	max := bignumber.MaxUint256
	_, _, err = CalcAmountIn(buyTaxedB, pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0xb", Amount: max}, TokenIn: "0xa"},
		func(pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) { t.Fatal("quoted"); return nil, nil })
	assert.ErrorIs(t, err, ErrInvalidAmount)
	_, _, err = CalcAmountIn(sellTaxedA, buy(500), inQuote(max, nil))
	assert.ErrorIs(t, err, ErrInvalidAmount)
}

// A negative amount (5 - 2^256 converts to 5) or a nil one is an error, unquoted, never a quote of
// the wrapped value; so is a negative amount the quote returns.
func TestTaxedInvalidAmounts(t *testing.T) {
	t.Parallel()
	wrapsTo5 := new(big.Int).Sub(big.NewInt(5), new(big.Int).Lsh(big.NewInt(1), 256))
	noOut := func(pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) { t.Fatal("quoted"); return nil, nil }
	noIn := func(pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) { t.Fatal("quoted"); return nil, nil }
	for _, amount := range []*big.Int{wrapsTo5, big.NewInt(-5), nil} {
		_, _, err := CalcAmountOut(sellTaxedA, pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: "0xa", Amount: amount}, TokenOut: "0xb"}, noOut)
		assert.ErrorIs(t, err, ErrInvalidAmount, "exact-in %v", amount)
		_, _, err = CalcAmountIn(buyTaxedB, pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: "0xb", Amount: amount}, TokenIn: "0xa"}, noIn)
		assert.ErrorIs(t, err, ErrInvalidAmount, "exact-out %v", amount)
	}
	_, _, err := CalcAmountOut(buyTaxedB, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0xa", Amount: big.NewInt(1000)}, TokenOut: "0xb"},
		outQuote(wrapsTo5, nil))
	assert.ErrorIs(t, err, ErrInvalidAmount, "the quote's output")
	_, _, err = CalcAmountIn(sellTaxedA, buy(500), inQuote(wrapsTo5, nil))
	assert.ErrorIs(t, err, ErrInvalidAmount, "the quote's input")
}

// Taxed holds integers of its own: a quote echoing the amount it was given, or the caller changing
// param or the result afterwards, never changes it. An untaxed leg of 2^256 is refused too.
func TestTaxedOwnsItsAmounts(t *testing.T) {
	t.Parallel()
	echoOut := func(p pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) { // out = the input it got
		return &pool.CalcAmountOutResult{TokenAmountOut: &pool.TokenAmount{Token: p.TokenOut, Amount: p.TokenAmountIn.Amount}}, nil
	}
	in := big.NewInt(500)
	res, taxed, err := CalcAmountOut(buyTaxedB, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0xa", Amount: in}, TokenOut: "0xb"}, echoOut)
	require.NoError(t, err)
	in.SetInt64(1)
	res.TokenAmountOut.Amount.SetInt64(1)
	assert.Equal(t, uint256.NewInt(500), taxed.EffectiveAmountIn, "exact-in, the untaxed input")
	assert.Equal(t, uint256.NewInt(500), taxed.GrossAmountOut, "exact-in, the quote's output")

	echoIn := func(p pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) { // in = the output it got
		return &pool.CalcAmountInResult{TokenAmountIn: &pool.TokenAmount{Token: p.TokenIn, Amount: p.TokenAmountOut.Amount}}, nil
	}
	out := big.NewInt(500)
	resIn, taxed, err := CalcAmountIn(sellTaxedA, pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0xb", Amount: out}, TokenIn: "0xa"}, echoIn)
	require.NoError(t, err)
	out.SetInt64(1)
	resIn.TokenAmountIn.Amount.SetInt64(1)
	assert.Equal(t, uint256.NewInt(500), taxed.GrossAmountOut, "exact-out, the untaxed output")
	assert.Equal(t, uint256.NewInt(500), taxed.EffectiveAmountIn, "exact-out, the quote's input")

	// A taxed leg is the amount the quote got: an integer of its own all the same.
	var quoted *big.Int
	_, taxed, err = CalcAmountOut(sellTaxedA, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0xa", Amount: big.NewInt(500)}, TokenOut: "0xb"},
		func(p pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
			quoted = p.TokenAmountIn.Amount
			return echoOut(p)
		})
	require.NoError(t, err)
	quoted.SetInt64(1)
	assert.Equal(t, uint256.NewInt(50), taxed.EffectiveAmountIn, "exact-in, the taxed input")
	_, taxed, err = CalcAmountIn(buyTaxedB, pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0xb", Amount: big.NewInt(10_000)}, TokenIn: "0xa"},
		func(p pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
			quoted = p.TokenAmountOut.Amount
			return echoIn(p)
		})
	require.NoError(t, err)
	quoted.SetInt64(1)
	assert.Equal(t, uint256.NewInt(10_101), taxed.GrossAmountOut, "exact-out, the taxed output")

	twoTo256 := new(big.Int).Lsh(big.NewInt(1), 256)
	_, _, err = CalcAmountOut(buyTaxedB, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0xa", Amount: twoTo256}, TokenOut: "0xb"},
		func(pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) { t.Fatal("quoted"); return nil, nil })
	assert.ErrorIs(t, err, ErrInvalidAmount, "exact-in, an untaxed input of 2^256")
	_, _, err = CalcAmountIn(sellTaxedA, pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0xb", Amount: twoTo256}, TokenIn: "0xa"},
		func(pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) { t.Fatal("quoted"); return nil, nil })
	assert.ErrorIs(t, err, ErrInvalidAmount, "exact-out, an untaxed output of 2^256")
}
