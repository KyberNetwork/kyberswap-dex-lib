package uniswapv3

import (
	"math"
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// denseGrid is from × factor^k up to to: many inputs that stop inside the same float run of empty words.
func denseGrid(from, to, factor float64) []uint256.Int {
	var out []uint256.Int
	for x := from; x < to; x *= factor {
		a, _ := new(big.Float).SetFloat64(math.Floor(x)).Int(nil)
		out = append(out, *uint256.MustFromBig(a))
	}
	return out
}

// Inputs that stop inside one float run match the swap, at every distance into the run.
func TestExactInQuoterDenseInFloatRuns(t *testing.T) {
	pools := quoterPools(t)
	for _, name := range []string{"dust full range", "avax dust", "deep full range", "zero liquidity gap",
		"concentrated gap", "int128 deep", "two liquidity runs"} {
		for _, z := range []bool{true, false} {
			quoteAll(t, pools[name], z, denseGrid(1e3, 1e33, 1.004), name+" dense")
		}
	}
}

// A float run's words are priced once per run start: inputs that stop inside the run read the words the inputs
// before them priced, instead of pricing the run again from its start.
func TestExactInQuoterPricesRunWordsOnce(t *testing.T) {
	pools := quoterPools(t)
	for _, name := range []string{"dust full range", "avax dust", "deep full range"} {
		for _, z := range []bool{true, false} {
			xs := denseGrid(1e6, 1e30, 1.01)
			q := quoteAll(t, pools[name], z, xs, name)
			words := 0
			for _, x := range xs {
				r, err := pools[name].GetOutputAmountV2(z, x, uint256.Int{})
				if err == nil {
					words = max(words, r.CrossEmptyWordLoops)
				}
			}
			require.Positive(t, q.loop.runWordsPriced, name)
			require.LessOrEqual(t, q.loop.runWordsPriced, 2*words+4*len(xs),
				"%s zeroForOne %v: %d words priced, %d words in the longest walk", name, z, q.loop.runWordsPriced, words)
			t.Logf("%s zeroForOne %v: %d words priced for %d inputs, longest walk %d words", name, z,
				q.loop.runWordsPriced, len(xs), words)
		}
	}
}
