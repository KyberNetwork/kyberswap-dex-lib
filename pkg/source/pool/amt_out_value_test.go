package pool

import (
	"errors"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

func TestAmtOutValueOf(t *testing.T) {
	require.Equal(t, AmtOutValue{}, AmtOutValueOf(nil))
	require.Equal(t, AmtOutValue{Gas: 3}, AmtOutValueOf(&CalcAmtOutResult{Gas: 3}))
	require.Equal(t, AmtOutValue{AmountOut: *uint256.NewInt(5), HasOut: true, Gas: 3},
		AmtOutValueOf(&CalcAmtOutResult{TokenAmountOut: &TokenAmt{Token: "b", Amount: *uint256.NewInt(5)}, Gas: 3}))
	require.Equal(t, AmtOutValue{AmountOut: *uint256.NewInt(5), RemainingIn: uint256.Int{}, HasOut: true,
		HasRemaining: true}, AmtOutValueOf(&CalcAmtOutResult{TokenAmountOut: &TokenAmt{Amount: *uint256.NewInt(5)},
		RemainingTokenAmountIn: &TokenAmt{}}), "a zero remainder is still a remainder")
}

func TestAmtOutValueIsValid(t *testing.T) {
	for _, res := range []*CalcAmtOutResult{
		{},
		{TokenAmountOut: &TokenAmt{}},
		{TokenAmountOut: &TokenAmt{Amount: *uint256.NewInt(1)}},
	} {
		v := AmtOutValueOf(res)
		require.Equal(t, res.IsValid(), v.IsValid())
	}
}

type valueTestQuoter struct {
	res    *CalcAmtOutResult
	err    error
	values int
}

func (q *valueTestQuoter) CalcAmtOut(CalcAmtOutParams) (*CalcAmtOutResult, error) {
	return q.res, q.err
}

type valueTestValueQuoter struct{ valueTestQuoter }

func (q *valueTestValueQuoter) CalcAmtOutValue(CalcAmtOutParams) (AmtOutValue, error) {
	q.values++
	return AmtOutValue{Gas: 42}, nil
}

func TestCalcAmtOutValue(t *testing.T) {
	res := &CalcAmtOutResult{TokenAmountOut: &TokenAmt{Amount: *uint256.NewInt(9)}, Gas: 1}
	v, err := CalcAmtOutValue(&valueTestQuoter{res: res}, CalcAmtOutParams{})
	require.NoError(t, err)
	require.Equal(t, AmtOutValueOf(res), v, "a quoter without values: its result's value")

	_, err = CalcAmtOutValue(&valueTestQuoter{res: res, err: errors.New("no")}, CalcAmtOutParams{})
	require.EqualError(t, err, "no")

	vq := &valueTestValueQuoter{valueTestQuoter{res: res}}
	v, err = CalcAmtOutValue(vq, CalcAmtOutParams{})
	require.NoError(t, err)
	require.Equal(t, AmtOutValue{Gas: 42}, v, "a value quoter's own value")
	require.Equal(t, 1, vq.values)
}
