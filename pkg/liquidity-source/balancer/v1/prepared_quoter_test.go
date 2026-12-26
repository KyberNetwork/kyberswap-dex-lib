package balancerv1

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

// randomPool is a pool of 2 or 3 tokens with limits that often cut quotes off and, now and then, an unbound
// token, no public swaps, a zero balance or weight, or a fee of a whole unit or more.
func randomPool(rng *rand.Rand) *PoolSimulator {
	n := 2 + rng.Intn(2)
	fee := uint256.NewInt(uint64(rng.Intn(1e17)))
	if rng.Intn(25) == 0 {
		fee.SetUint64(1e18 + uint64(rng.Intn(2)))
	}
	s := &PoolSimulator{records: map[string]Record{}, publicSwap: rng.Intn(20) != 0, swapFee: fee,
		totalAmountsIn: map[string]*uint256.Int{}, maxTotalAmountsIn: map[string]*uint256.Int{}}
	for i := range n {
		token := string(rune('a' + i))
		s.Info.Tokens = append(s.Info.Tokens, token)
		balance := randU256(rng, 110)
		if rng.Intn(20) == 0 {
			balance.Clear()
		}
		denorm := uint256.NewInt(1e18 + rng.Uint64()%17e18)
		if rng.Intn(30) == 0 {
			denorm.Clear()
		}
		s.Info.Reserves = append(s.Info.Reserves, balance.ToBig())
		s.records[token] = Record{Bound: rng.Intn(20) != 0, Balance: balance, Denorm: denorm}
		s.totalAmountsIn[token] = randU256(rng, 80)
		s.maxTotalAmountsIn[token] = randU256(rng, 120)
	}
	return s
}

// A prepared quoter quotes as the IPoolSim adapter's CalcAmtOut, result and error, at a wide grid of amounts in
// shuffled order.
func TestPreparedQuoterMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(1))
	quotes := 0
	for range 400 {
		s := randomPool(rng)
		sim := pool.AsIPoolSim(s)
		for _, in := range s.Info.Tokens {
			for _, out := range s.Info.Tokens {
				if in == out {
					continue
				}
				q := pool.NewAmtOutQuoter(sim, in, out)
				require.NotNil(t, q)
				var amounts []uint256.Int
				for a := uint256.NewInt(1); a.BitLen() < 120; a.Mul(a, uint256.NewInt(3)) {
					amounts = append(amounts, *a)
					amounts = append(amounts, *randU256(rng, a.BitLen()+1))
				}
				rng.Shuffle(len(amounts), func(i, j int) { amounts[i], amounts[j] = amounts[j], amounts[i] })
				for _, a := range amounts {
					param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: a}, TokenOut: out}
					want, wantErr := sim.CalcAmtOut(param)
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
