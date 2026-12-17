package pool

import (
	"context"
	"errors"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// doubler quotes twice the input, an error for an input of 7 and a panic for an input of 13.
type doubler struct {
	Pool
	calls int
}

var errSeven = errors.New("seven")

func (d *doubler) CalcAmtOut(param CalcAmtOutParams) (*CalcAmtOutResult, error) {
	d.calls++
	switch param.TokenAmountIn.Amount.Uint64() {
	case 7:
		return nil, errSeven
	case 13:
		panic("thirteen")
	}
	out := &TokenAmt{Token: param.TokenOut}
	out.Amount.Lsh(&param.TokenAmountIn.Amount, 1)
	return &CalcAmtOutResult{TokenAmountOut: out}, nil
}
func (d *doubler) UpdateState(UpdateStateParams)         {}
func (d *doubler) CloneState() IPoolSim                  { return d }
func (d *doubler) GetMetaInfo(string, string) any        { return nil }
func (d *doubler) CanSwapTo(string) []string             { return nil }
func (d *doubler) CanSwapFrom(string) []string           { return nil }
func (d *doubler) GetTokenIndex(string) int              { return 0 }
func (d *doubler) GetReserves() []uint256.Int            { return nil }
func (d *doubler) CalcLimit() map[string]*uint256.Int    { return nil }
func (d *doubler) GetApprovalAddress(_, _ string) string { return "" }

// multiDoubler is doubler with its own CalcAmtOuts, which quotes three times the input so a test can tell which
// path ran; panicky makes it panic, short makes it return one quote too few, failing makes it return an error.
type multiDoubler struct {
	doubler
	multiCalls              int
	panicky, short, failing bool
	gotParam                CalcAmtOutParams
}

func (m *multiDoubler) CalcAmtOuts(param CalcAmtOutParams, amountsIn []uint256.Int) ([]AmtOutQuote, error) {
	m.multiCalls++
	m.gotParam = param
	if m.panicky {
		panic("boom")
	} else if m.failing {
		return nil, errSeven
	} else if err := ValidateAmountsIn(amountsIn); err != nil {
		return nil, err
	}
	quotes := make([]AmtOutQuote, len(amountsIn))
	for i := range amountsIn {
		out := &TokenAmt{Token: param.TokenOut}
		out.Amount.Mul(&amountsIn[i], uint256.NewInt(3))
		quotes[i].Result = &CalcAmtOutResult{TokenAmountOut: out}
	}
	if m.short {
		quotes = quotes[1:]
	}
	return quotes, nil
}

func (m *multiDoubler) MultiAmtOutSimulator() IPoolSim { return m }

// wrapper embeds multiDoubler and changes CalcAmtOut: it inherits CalcAmtOuts and MultiAmtOutSimulator.
type wrapper struct {
	*multiDoubler
}

func (w *wrapper) CalcAmtOut(param CalcAmtOutParams) (*CalcAmtOutResult, error) {
	return &CalcAmtOutResult{TokenAmountOut: &TokenAmt{Token: param.TokenOut, Amount: *uint256.NewInt(1000)}}, nil
}

func u256s(xs ...uint64) []uint256.Int {
	out := make([]uint256.Int, len(xs))
	for i, x := range xs {
		out[i].SetUint64(x)
	}
	return out
}

// outs is each quote's output, or -100 for an error.
func outs(t *testing.T, quotes []AmtOutQuote) []int64 {
	t.Helper()
	out := make([]int64, len(quotes))
	for i, q := range quotes {
		if q.Err != nil {
			require.Nil(t, q.Result)
			out[i] = -100
			continue
		}
		require.NotNil(t, q.Result)
		out[i] = int64(q.Result.TokenAmountOut.Amount.Uint64())
	}
	return out
}

func TestValidateAmountsIn(t *testing.T) {
	var top uint256.Int
	top.SetAllOne()
	for _, tc := range []struct {
		name    string
		amounts []uint256.Int
		ok      bool
	}{
		{"nil list", nil, true},
		{"empty", []uint256.Int{}, true},
		{"one", u256s(5), true},
		{"zero", u256s(0), true},
		{"ascending", u256s(0, 1, 2, 1000), true},
		{"equal neighbours", u256s(3, 3, 3), true},
		{"up to 2^256-1", append(u256s(0, 1), top, top), true},
		{"descending", u256s(2, 1), false},
		{"dip at the end", u256s(1, 2, 3, 2), false},
		{"dip after the top", append(u256s(1), top, *uint256.NewInt(5)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAmountsIn(tc.amounts)
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrInvalidAmountsIn)
			}
		})
	}
}

func TestCalcAmtOutsFallsBackPerAmount(t *testing.T) {
	d := &doubler{}
	limit := &fakeLimit{}
	quotes, err := CalcAmtOuts(context.Background(), d, "a", "b", limit, u256s(1, 7, 9, 13, 14))
	require.NoError(t, err)
	assert.Equal(t, []int64{2, -100, 18, -100, 28}, outs(t, quotes))
	assert.ErrorIs(t, quotes[1].Err, errSeven)
	assert.ErrorContains(t, quotes[3].Err, "panicked", "a panic is that amount's error")
	assert.Equal(t, "b", quotes[0].Result.TokenAmountOut.Token)
	assert.Equal(t, 5, d.calls)
}

func TestCalcAmtOutsEmptyAndInvalid(t *testing.T) {
	d := &multiDoubler{}
	quotes, err := CalcAmtOuts(context.Background(), d, "a", "b", nil, nil)
	require.NoError(t, err)
	assert.Empty(t, quotes)

	before := d.multiCalls
	quotes, err = CalcAmtOuts(context.Background(), d, "a", "b", nil, u256s(2, 1))
	assert.ErrorIs(t, err, ErrInvalidAmountsIn)
	assert.Nil(t, quotes)
	assert.Equal(t, before, d.multiCalls, "an invalid list quotes nothing")
	assert.Zero(t, d.calls)

	plain := &doubler{}
	_, err = CalcAmtOuts(context.Background(), plain, "a", "b", nil, u256s(3, 2))
	assert.ErrorIs(t, err, ErrInvalidAmountsIn, "the fallback validates too")
	assert.Zero(t, plain.calls)
}

func TestCalcAmtOutsUsesOwnImplementation(t *testing.T) {
	m := &multiDoubler{}
	limit := &fakeLimit{}
	quotes, err := CalcAmtOuts(context.Background(), m, "a", "b", limit, u256s(1, 2, 2))
	require.NoError(t, err)
	assert.Equal(t, []int64{3, 6, 6}, outs(t, quotes))
	assert.Equal(t, 1, m.multiCalls)
	assert.Zero(t, m.calls)
	assert.Equal(t, "a", m.gotParam.TokenAmountIn.Token)
	assert.True(t, m.gotParam.TokenAmountIn.Amount.IsZero())
	assert.Equal(t, "b", m.gotParam.TokenOut)
	assert.Same(t, limit, m.gotParam.Limit)
}

func TestCalcAmtOutsSkipsInheritedImplementation(t *testing.T) {
	w := &wrapper{&multiDoubler{}}
	var _ IMultiAmtOutSimulator = w // it does implement the interface, by embedding
	quotes, err := CalcAmtOuts(context.Background(), w, "a", "b", nil, u256s(1, 2))
	require.NoError(t, err)
	assert.Equal(t, []int64{1000, 1000}, outs(t, quotes), "the embedding type's own CalcAmtOut")
	assert.Zero(t, w.multiCalls)
}

func TestCalcAmtOutsFailureFallsBack(t *testing.T) {
	for name, m := range map[string]*multiDoubler{
		"panic":       {panicky: true},
		"error":       {failing: true},
		"wrong count": {short: true},
	} {
		t.Run(name, func(t *testing.T) {
			quotes, err := CalcAmtOuts(context.Background(), m, "a", "b", nil, u256s(1, 7))
			require.NoError(t, err)
			assert.Equal(t, []int64{2, -100}, outs(t, quotes))
			assert.Equal(t, 1, m.multiCalls)
			assert.Equal(t, 2, m.calls)
		})
	}
}
