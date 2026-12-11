package tokentax

import (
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
	sellTaxedA = NewHandler(&TaxInfo{Token: "0xa", SellTaxBps: uint256.NewInt(9000)})
	buyTaxedB  = NewHandler(&TaxInfo{Token: "0xb", BuyTaxBps: uint256.NewInt(100)})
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
	assert.Equal(t, Taxed{EffectiveAmountIn: big.NewInt(100_000), GrossAmountOut: big.NewInt(777)}, taxed)
	assert.Equal(t, big.NewInt(1_000_000), param.TokenAmountIn.Amount)

	res, taxed, err = CalcAmountOut(buyTaxedB, sell(1000), outQuote(big.NewInt(10_000), nil))
	require.NoError(t, err)
	assert.Equal(t, big.NewInt(9900), res.TokenAmountOut.Amount)
	assert.Equal(t, big.NewInt(10_000), taxed.GrossAmountOut)
}

// A swap neither side of which is taxed is the quote's, untouched, partial fill included.
func TestUntaxedPassesThrough(t *testing.T) {
	t.Parallel()
	for _, h := range []Handler{{}, NewHandler(&TaxInfo{Token: "0xc", SellTaxBps: uint256.NewInt(500)})} {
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

// A taxed swap the pool fills only in part is an error, either side taxed, exact-in and exact-out.
func TestTaxedPartialFill(t *testing.T) {
	t.Parallel()
	for name, h := range map[string]Handler{"sell taxed": sellTaxedA, "buy taxed": buyTaxedB} {
		_, _, err := CalcAmountOut(h, sell(1_000_000), outQuote(big.NewInt(500), big.NewInt(1)))
		assert.ErrorIs(t, err, ErrTaxedPartialFill, name)
		_, _, err = CalcAmountIn(h, buy(500), inQuote(big.NewInt(1_000_000), big.NewInt(1)))
		assert.ErrorIs(t, err, ErrTaxedPartialFill, name)
	}
}

// Under a heavy sell tax the input can exceed 2^128 while what the pool is credited stays small:
// exact-out returns the least such input, and exact-in takes it back to the same credit.
func TestHeavyTaxRoundTrip(t *testing.T) {
	t.Parallel()
	credited := new(big.Int).Lsh(big.NewInt(1), 126)
	res, taxed, err := CalcAmountIn(sellTaxedA, buy(500), inQuote(credited, nil))
	require.NoError(t, err)
	assert.Equal(t, credited, taxed.EffectiveAmountIn)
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

// A 100% tax on the side used, or a gross-up past uint256, is an error; never a zero or
// MaxUint256 amount handed on.
func TestTaxedErrors(t *testing.T) {
	t.Parallel()
	blocked := NewHandler(&TaxInfo{Token: "0xa", SellTaxBps: uint256.NewInt(10000)})
	_, _, err := CalcAmountOut(blocked, sell(1000), outQuote(big.NewInt(1), nil))
	assert.ErrorIs(t, err, ErrTokenTaxed)
	_, _, err = CalcAmountIn(blocked, buy(1), inQuote(big.NewInt(1), nil))
	assert.ErrorIs(t, err, ErrTokenTaxed)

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
	assert.Equal(t, big.NewInt(500), taxed.EffectiveAmountIn, "exact-in, the untaxed input")
	assert.Equal(t, big.NewInt(500), taxed.GrossAmountOut, "exact-in, the quote's output")

	echoIn := func(p pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) { // in = the output it got
		return &pool.CalcAmountInResult{TokenAmountIn: &pool.TokenAmount{Token: p.TokenIn, Amount: p.TokenAmountOut.Amount}}, nil
	}
	out := big.NewInt(500)
	resIn, taxed, err := CalcAmountIn(sellTaxedA, pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0xb", Amount: out}, TokenIn: "0xa"}, echoIn)
	require.NoError(t, err)
	out.SetInt64(1)
	resIn.TokenAmountIn.Amount.SetInt64(1)
	assert.Equal(t, big.NewInt(500), taxed.GrossAmountOut, "exact-out, the untaxed output")
	assert.Equal(t, big.NewInt(500), taxed.EffectiveAmountIn, "exact-out, the quote's input")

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
	assert.Equal(t, big.NewInt(50), taxed.EffectiveAmountIn, "exact-in, the taxed input")
	_, taxed, err = CalcAmountIn(buyTaxedB, pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0xb", Amount: big.NewInt(10_000)}, TokenIn: "0xa"},
		func(p pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
			quoted = p.TokenAmountOut.Amount
			return echoIn(p)
		})
	require.NoError(t, err)
	quoted.SetInt64(1)
	assert.Equal(t, big.NewInt(10_101), taxed.GrossAmountOut, "exact-out, the taxed output")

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
