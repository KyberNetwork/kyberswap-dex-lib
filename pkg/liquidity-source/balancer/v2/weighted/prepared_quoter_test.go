package weighted

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func randU256(rng *rand.Rand, maxBits int) *uint256.Int {
	bits := 1 + rng.Intn(maxBits)
	b := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(bits)))
	return uint256.MustFromBig(b)
}

// randomWeightedPool is a direct-swap pool with 2 or 3 tokens, of version 1 or later, with limits that often cut
// quotes off and, now and then, a paused pool, a zero reserve or an exponent that does not fit.
func randomWeightedPool(rng *rand.Rand) *PoolSimulator {
	n := 2 + rng.Intn(2)
	s := &PoolSimulator{paused: rng.Intn(20) == 0, swapFeePercentage: uint256.NewInt(uint64(rng.Intn(1e16))),
		poolTypeVer: 1 + rng.Intn(4)}
	for i := range n {
		s.Info.Tokens = append(s.Info.Tokens, string(rune('a'+i)))
		reserve := randU256(rng, 100)
		if rng.Intn(15) == 0 {
			reserve.Clear()
		}
		s.Info.Reserves = append(s.Info.Reserves, reserve.ToBig())
		sf := uint256.NewInt(1e18)
		if rng.Intn(2) == 0 {
			sf.Mul(sf, uint256.NewInt(1e12))
		}
		s.scalingFactors = append(s.scalingFactors, sf)
		w := uint256.NewInt(uint64(1e17 + rng.Intn(8e17)))
		if rng.Intn(25) == 0 {
			w.Clear()
		}
		s.normalizedWeights = append(s.normalizedWeights, w)
		s.totalAmountsIn = append(s.totalAmountsIn, randU256(rng, 80))
		s.scaledMaxTotalAmountsIn = append(s.scaledMaxTotalAmountsIn, randU256(rng, 120))
	}
	return s
}

// A prepared quoter quotes as CalcAmtOut, result and error, at a wide grid of amounts in shuffled order.
func TestPreparedQuoterMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(1))
	quotes := 0
	for range 400 {
		s := randomWeightedPool(rng)
		for _, in := range s.Info.Tokens {
			for _, out := range s.Info.Tokens {
				if in == out {
					continue
				}
				q := pool.NewAmtOutQuoter(s, in, out)
				require.NotNil(t, q)
				var amounts []uint256.Int
				for a := uint256.NewInt(1); a.BitLen() < 120; a.Mul(a, uint256.NewInt(3)) {
					amounts = append(amounts, *a)
					amounts = append(amounts, *randU256(rng, a.BitLen()+1))
				}
				rng.Shuffle(len(amounts), func(i, j int) { amounts[i], amounts[j] = amounts[j], amounts[i] })
				for _, a := range amounts {
					param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: a}, TokenOut: out}
					want, wantErr := s.CalcAmtOut(param)
					got, gotErr := q.CalcAmtOut(param)
					require.Equal(t, wantErr, gotErr)
					require.Equal(t, want, got)
					quotes++
				}
			}
		}
	}
	t.Log(quotes, "quotes")
}
