package testutil

import (
	"errors"
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestAmtOutGrids(t *testing.T) {
	gs := AmtOutGrids(rand.New(rand.NewSource(1)), 40)
	require.Len(t, gs, 4)
	up, down, shuffled, saw := gs[0], gs[1], gs[2], gs[3]
	require.Equal(t, uint64(1), up[0].Uint64())
	for i := 1; i < len(up); i++ {
		require.True(t, up[i].Gt(&up[i-1]), "increasing")
		require.True(t, down[i].Lt(&down[i-1]), "decreasing")
	}
	require.True(t, up[len(up)-1].Lt(new(uint256.Int).Lsh(uint256.NewInt(1), 40)))
	require.ElementsMatch(t, up, shuffled)
	require.Len(t, saw, 3*len(up))
	for i, x := range up { // the third leg is a little below the first, never above it
		require.False(t, saw[2*len(up)+i].Gt(&x))
	}

	for _, bits := range []int{0, 1} { // the smallest grids: the amount 1 alone
		gs := AmtOutGrids(rand.New(rand.NewSource(2)), bits)
		require.Len(t, gs[0], 1)
		require.Len(t, gs[3], 3)
	}
}

func TestAmtOutValueDiff(t *testing.T) {
	res := &pool.CalcAmtOutResult{TokenAmountOut: &pool.TokenAmt{Amount: *uint256.NewInt(7)},
		RemainingTokenAmountIn: &pool.TokenAmt{Amount: *uint256.NewInt(2)}, Gas: 9}
	v := pool.AmtOutValue{AmountOut: *uint256.NewInt(7), RemainingIn: *uint256.NewInt(2), HasOut: true,
		HasRemaining: true, Gas: 9}
	require.Empty(t, AmtOutValueDiff(res, nil, v, nil))
	w := v
	w.Gas = 10
	require.NotEmpty(t, AmtOutValueDiff(res, nil, w, nil))
	w = v
	w.HasRemaining = false
	require.NotEmpty(t, AmtOutValueDiff(res, nil, w, nil))
	require.NotEmpty(t, AmtOutValueDiff(res, nil, v, errors.New("x")))
	require.NotEmpty(t, AmtOutValueDiff(nil, errors.New("x"), pool.AmtOutValue{}, errors.New("y")))
	require.Empty(t, AmtOutValueDiff(nil, errors.New("x"), pool.AmtOutValue{}, errors.New("x")))
	require.NotEmpty(t, AmtOutValueDiff(nil, errors.New("x"), v, errors.New("x")), "an error carries no value")
	require.Empty(t, AmtOutValueDiff(nil, nil, pool.AmtOutValue{}, nil), "a nil result is the zero value")
}
