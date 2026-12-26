package testutil

import (
	"fmt"
	"math/rand"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// AmtOutGrids are amount sequences as a sampler asks a quoter for them: an increasing grid (x1.25 from 1 to below
// 2^maxBits), the same grid decreasing, shuffled, and a sawtooth (up, back down to the start, up again with each
// amount a little smaller, so later asks fall between earlier ones). maxBits is at least 1.
func AmtOutGrids(rng *rand.Rand, maxBits int) [][]uint256.Int {
	limit := new(uint256.Int).Lsh(uint256.NewInt(1), uint(max(maxBits, 1)))
	var up []uint256.Int
	for x := uint256.NewInt(1); x.Lt(limit); {
		up = append(up, *x)
		next := new(uint256.Int).Div(new(uint256.Int).Mul(x, uint256.NewInt(5)), uint256.NewInt(4))
		if !next.Gt(x) {
			next.AddUint64(x, 1)
		}
		x = next
	}
	down := make([]uint256.Int, len(up))
	for i := range up {
		down[i] = up[len(up)-1-i]
	}
	shuffled := append([]uint256.Int(nil), up...)
	rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	saw := append(append([]uint256.Int(nil), up...), down...)
	for _, x := range up {
		var y uint256.Int
		y.Sub(&x, new(uint256.Int).Div(&x, uint256.NewInt(uint64(3+rng.Intn(5)))))
		saw = append(saw, y)
	}
	return [][]uint256.Int{up, down, shuffled, saw}
}

// AmtOutValueDiff is how a value quote (v, verr) differs from pool.AmtOutValueOf of a CalcAmtOut (res, err): ""
// when the errors' texts and the values are equal (a quote with an error has the zero value).
func AmtOutValueDiff(res *pool.CalcAmtOutResult, err error, v pool.AmtOutValue, verr error) string {
	if fmt.Sprint(err) != fmt.Sprint(verr) {
		return fmt.Sprintf("errors %v, %v", err, verr)
	}
	want := pool.AmtOutValue{}
	if err == nil {
		want = pool.AmtOutValueOf(res)
	}
	if want != v {
		return fmt.Sprintf("values %+v, %+v", want, v)
	}
	return ""
}
