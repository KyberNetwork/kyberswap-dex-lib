package tokentax

import (
	"errors"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The pricing wrappers around a stand-in for a pool's untaxed quote.
var (
	sellTaxedA = NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xa", SellTaxBps: uint256.NewInt(9000)})
	buyTaxedB  = NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xb", BuyTaxBps: uint256.NewInt(100)})
)

func u(n uint64) *uint256.Int { return uint256.NewInt(n) }

func remainder(token string, amount *uint256.Int) *pool.TokenAmt {
	if amount == nil {
		return nil
	}
	return &pool.TokenAmt{Token: token, Amount: *amount}
}

func outQuote(out, remaining *uint256.Int) func(pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return func(p pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
		return &pool.CalcAmtOutResult{TokenAmountOut: &pool.TokenAmt{Token: p.TokenOut, Amount: *out},
			RemainingTokenAmountIn: remainder(p.TokenAmountIn.Token, remaining)}, nil
	}
}

func inQuote(in, remaining *uint256.Int) func(pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	return func(p pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
		return &pool.CalcAmtInResult{TokenAmountIn: &pool.TokenAmt{Token: p.TokenIn, Amount: *in},
			RemainingTokenAmountOut: remainder(p.TokenAmountOut.Token, remaining)}, nil
	}
}

func sell(amount uint64) pool.CalcAmtOutParams {
	return pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: "0xa", Amount: *u(amount)}, TokenOut: "0xb"}
}

func buy(amount uint64) pool.CalcAmtInParams {
	return pool.CalcAmtInParams{TokenAmountOut: pool.TokenAmt{Token: "0xb", Amount: *u(amount)}, TokenIn: "0xa"}
}

// The quote gets the input less the sell tax; the swapper gets the output less the buy tax; Taxed
// carries what moves at the pool. The caller's amount is not touched.
func TestCalcAmtOut(t *testing.T) {
	t.Parallel()
	param := sell(1_000_000)
	var seen uint256.Int
	res, taxed, err := CalcAmtOut(sellTaxedA, param, func(p pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
		seen = p.TokenAmountIn.Amount
		return outQuote(u(777), nil)(p)
	})
	require.NoError(t, err)
	assert.Equal(t, u(100_000), &seen)
	assert.Equal(t, u(777), &res.TokenAmountOut.Amount)
	assert.Equal(t, Taxed{EffectiveAmountIn: uint256.NewInt(100_000), GrossAmountOut: uint256.NewInt(777)}, taxed)
	assert.Equal(t, u(1_000_000), &param.TokenAmountIn.Amount)

	res, taxed, err = CalcAmtOut(buyTaxedB, sell(1000), outQuote(u(10_000), nil))
	require.NoError(t, err)
	assert.Equal(t, u(9900), &res.TokenAmountOut.Amount)
	assert.Equal(t, uint256.NewInt(10_000), taxed.GrossAmountOut)
}

// A swap neither side of which is taxed is the quote's, untouched, partial fill included.
func TestUntaxedPassesThrough(t *testing.T) {
	t.Parallel()
	for _, h := range []Handler{{}, NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xc", SellTaxBps: uint256.NewInt(500)})} {
		res, taxed, err := CalcAmtOut(h, sell(1000), outQuote(u(500), u(1)))
		require.NoError(t, err)
		assert.Equal(t, u(500), &res.TokenAmountOut.Amount)
		assert.Equal(t, u(1), &res.RemainingTokenAmountIn.Amount)
		assert.Equal(t, Taxed{}, taxed)

		resIn, taxed, err := CalcAmtIn(h, buy(500), inQuote(u(1000), u(1)))
		require.NoError(t, err)
		assert.Equal(t, u(1000), &resIn.TokenAmountIn.Amount)
		assert.Equal(t, u(1), &resIn.RemainingTokenAmountOut.Amount)
		assert.Equal(t, Taxed{}, taxed)
	}
}

// cappedOut and cappedIn are a pool trading 1:1 up to filled a side; exact-in it refuses an amount of 1.
func cappedOut(filled uint64) func(pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return func(p pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
		in := p.TokenAmountIn.Amount.Uint64()
		if in <= 1 {
			return nil, errTooSmall
		}
		return outQuote(u(min(in, filled)), u(max(in, filled)-filled))(p)
	}
}

func cappedIn(filled uint64) func(pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	return func(p pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
		out := p.TokenAmountOut.Amount.Uint64()
		return inQuote(u(min(out, filled)), u(max(out, filled)-filled))(p)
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
		in, wantOut, wantLeft     uint64 // exact-in
		out, wantIn, wantUnfilled uint64 // exact-out
		effective, gross          uint64 // what the pool moves, both ways
	}{
		// 1111 in delivers 1111-111 = 1000, the pool's fill; 1110 delivers 999.
		"sell taxed": {sell10, 2000, 1000, 889, 1100, 1111, 100, 1000, 1000},
		"buy taxed":  {buy10, 2000, 900, 1000, 950, 1000, 50, 1000, 1000},
	} {
		res, taxed, err := CalcAmtOut(tc.h, sell(tc.in), cappedOut(1000))
		require.NoError(t, err, name)
		assert.Equal(t, u(tc.wantOut), &res.TokenAmountOut.Amount, name)
		assert.Equal(t, u(tc.wantLeft), &res.RemainingTokenAmountIn.Amount, name)
		assert.Equal(t, Taxed{EffectiveAmountIn: u(tc.effective), GrossAmountOut: u(tc.gross)}, taxed, name)

		resIn, taxed, err := CalcAmtIn(tc.h, buy(tc.out), cappedIn(1000))
		require.NoError(t, err, name)
		assert.Equal(t, u(tc.wantIn), &resIn.TokenAmountIn.Amount, name)
		assert.Equal(t, u(tc.wantUnfilled), &resIn.RemainingTokenAmountOut.Amount, name)
		assert.Equal(t, Taxed{EffectiveAmountIn: u(tc.effective), GrossAmountOut: u(tc.gross)}, taxed, name)

		back, _, err := CalcAmtOut(tc.h, sell(tc.wantIn), cappedOut(1000))
		require.NoError(t, err, name)
		assert.Equal(t, u(tc.out-tc.wantUnfilled), &back.TokenAmountOut.Amount, "%s: the round trip", name)
		assert.True(t, back.RemainingTokenAmountIn.Amount.IsZero(), name)
	}

	// a remainder past what was asked of the pool, in units of its own: never an error
	res, taxed, err := CalcAmtOut(sell10, sell(1000), outQuote(u(5), u(900)))
	require.NoError(t, err)
	assert.Equal(t, u(900), &res.RemainingTokenAmountIn.Amount)
	assert.Equal(t, Taxed{EffectiveAmountIn: uint256.NewInt(900), GrossAmountOut: uint256.NewInt(5)}, taxed)
	resIn, taxed, err := CalcAmtIn(buy10, buy(900), inQuote(u(5), u(1001)))
	require.NoError(t, err)
	assert.Equal(t, u(1001), &resIn.RemainingTokenAmountOut.Amount)
	assert.Equal(t, Taxed{EffectiveAmountIn: uint256.NewInt(5), GrossAmountOut: uint256.NewInt(999)}, taxed)
}

// What the pool refuses of what the sell tax leaves is the pool's error, as the swap would give nothing.
func TestTaxedPoolErrorStands(t *testing.T) {
	t.Parallel()
	_, _, err := CalcAmtOut(sellTaxedA, sell(2), cappedOut(1000)) // 90%: 1 of 2 arrives
	assert.ErrorIs(t, err, errTooSmall)
}

// Under a heavy sell tax the input can exceed 2^128 while what the pool is credited stays small:
// exact-out returns the least such input, and exact-in takes it back to the same credit.
func TestHeavyTaxRoundTrip(t *testing.T) {
	t.Parallel()
	credited := new(uint256.Int).Lsh(u(1), 126)
	res, taxed, err := CalcAmtIn(sellTaxedA, buy(500), inQuote(credited, nil))
	require.NoError(t, err)
	assert.Equal(t, credited, taxed.EffectiveAmountIn)
	amountIn := res.TokenAmountIn.Amount
	assert.Greater(t, amountIn.BitLen(), 128)

	var seen uint256.Int
	param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: "0xa", Amount: amountIn}, TokenOut: "0xb"}
	_, _, err = CalcAmtOut(sellTaxedA, param, func(p pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
		seen = p.TokenAmountIn.Amount
		return outQuote(u(500), nil)(p)
	})
	require.NoError(t, err)
	assert.Equal(t, credited, &seen)

	less := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: "0xa",
		Amount: *new(uint256.Int).Sub(&amountIn, u(1))}, TokenOut: "0xb"}
	_, _, err = CalcAmtOut(sellTaxedA, less, func(p pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
		seen = p.TokenAmountIn.Amount
		return outQuote(u(500), nil)(p)
	})
	require.NoError(t, err)
	assert.Equal(t, -1, seen.Cmp(credited), "a wei less credits less: the input is the least")
}

// A stored 100% tax is quoted untaxed. The least amount a tax leaves is never zero, and a gross-up
// past uint256 is an error, never a MaxUint256 amount handed on.
func TestFullAndHeavyTax(t *testing.T) {
	t.Parallel()
	full := NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xa", SellTaxBps: uint256.NewInt(10000)})
	res, taxed, err := CalcAmtOut(full, sell(1000), outQuote(u(7), nil))
	require.NoError(t, err)
	assert.Equal(t, u(7), &res.TokenAmountOut.Amount)
	assert.Equal(t, Taxed{}, taxed)
	resIn, _, err := CalcAmtIn(full, buy(1), inQuote(u(7), nil))
	require.NoError(t, err)
	assert.Equal(t, u(7), &resIn.TokenAmountIn.Amount)

	heavy := NewHandler(&TaxInfo{ProbeVersion: CurrentProbeVersion, Token: "0xa", SellTaxBps: uint256.NewInt(9999)})
	_, taxed, err = CalcAmtOut(heavy, sell(1), outQuote(u(7), nil))
	require.NoError(t, err)
	assert.Equal(t, uint256.NewInt(1), taxed.EffectiveAmountIn)

	max := new(uint256.Int).SetAllOne()
	_, _, err = CalcAmtIn(buyTaxedB, pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: "0xb", Amount: *max}, TokenIn: "0xa"},
		func(pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) { t.Fatal("quoted"); return nil, nil })
	assert.ErrorIs(t, err, ErrInvalidAmount)
	_, _, err = CalcAmtIn(sellTaxedA, buy(500), inQuote(max, nil))
	assert.ErrorIs(t, err, ErrInvalidAmount)
}

// A zero amount is an error, unquoted; so is a zero output the quote returns.
func TestTaxedInvalidAmounts(t *testing.T) {
	t.Parallel()
	_, _, err := CalcAmtOut(sellTaxedA, sell(0),
		func(pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) { t.Fatal("quoted"); return nil, nil })
	assert.ErrorIs(t, err, ErrInvalidAmount, "exact-in")
	_, _, err = CalcAmtIn(buyTaxedB, buy(0),
		func(pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) { t.Fatal("quoted"); return nil, nil })
	assert.ErrorIs(t, err, ErrInvalidAmount, "exact-out")
	_, _, err = CalcAmtOut(buyTaxedB, sell(1000), outQuote(u(0), nil))
	assert.ErrorIs(t, err, ErrInvalidAmount, "the quote's output")
}

// Taxed holds integers of its own: the caller changing the result afterwards never changes it.
func TestTaxedOwnsItsAmounts(t *testing.T) {
	t.Parallel()
	res, taxed, err := CalcAmtOut(buyTaxedB, sell(500), outQuote(u(500), nil))
	require.NoError(t, err)
	res.TokenAmountOut.Amount.SetUint64(1)
	assert.Equal(t, Taxed{EffectiveAmountIn: u(500), GrossAmountOut: u(500)}, taxed, "exact-in")

	resIn, taxed, err := CalcAmtIn(sellTaxedA, buy(500), inQuote(u(500), nil))
	require.NoError(t, err)
	resIn.TokenAmountIn.Amount.SetUint64(1)
	assert.Equal(t, Taxed{EffectiveAmountIn: u(500), GrossAmountOut: u(500)}, taxed, "exact-out")
}
