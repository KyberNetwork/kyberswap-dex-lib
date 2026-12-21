package maverickv1

import (
	"fmt"
	"math/big"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func calcOutRecovered(q pool.IAmtOutQuoter, p pool.CalcAmtOutParams) (r *pool.CalcAmtOutResult, err error) {
	defer func() {
		if x := recover(); x != nil {
			r, err = nil, fmt.Errorf("panic: %v", x)
		}
	}()
	return q.CalcAmtOut(p)
}

// randomAmtOutQuoterPool is the sample pool with its fee, protocol fee, decimals and active tick drawn from rng, after
// a few random swaps.
func randomAmtOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	ep := rawPool
	ep.Tokens = nil
	for _, tk := range rawPool.Tokens {
		c := *tk
		if rng.Intn(4) == 0 {
			c.Decimals = uint8([]int{0, 6, 8, 18, 24}[rng.Intn(5)])
		}
		ep.Tokens = append(ep.Tokens, &c)
	}
	var extra map[string]any
	dec := json.NewDecoder(strings.NewReader(ep.Extra))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&extra))
	if rng.Intn(2) == 0 {
		extra["fee"] = json.Number(fmt.Sprint(rng.Int63n(5e16)))
	}
	if rng.Intn(3) == 0 {
		extra["protocFeeRatio"] = json.Number(fmt.Sprint(rng.Int63n(3e17)))
	}
	if rng.Intn(4) == 0 {
		if at, err := extra["tick"].(json.Number).Int64(); err == nil {
			extra["tick"] = int(at) + rng.Intn(9) - 4
		}
	}
	b, err := json.Marshal(extra)
	require.NoError(t, err)
	ep.Extra = string(b)
	p, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	for range rng.Intn(4) {
		in := rng.Intn(2)
		tin := pool.TokenAmount{Token: p.Info.Tokens[in],
			Amount: new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(40+rng.Intn(40))))}
		res, err := p.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: p.Info.Tokens[1-in]})
		if err == nil {
			p.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: tin, TokenAmountOut: *res.TokenAmountOut,
				SwapInfo: res.SwapInfo})
		}
	}
	return p
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random states of the sample pool through the amount-out quoter and through
// the pool's IPoolSim adapter, in a random order and both ways on one quoter: every result, swap info and error must be
// the same.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(3))
	var quotes, failed, marks int
	rounds := testutil.Rounds(300)
	for range rounds {
		p := randomAmtOutQuoterPool(t, rng)
		sim := pool.AsIPoolSim(p)
		a, b := p.Info.Tokens[0], p.Info.Tokens[1]
		for _, dir := range [][2]string{{a, b}, {b, a}, {a, "x"}} {
			q := pool.NewAmtOutQuoter(sim, dir[0], dir[1])
			require.NotNil(t, q)
			for range 120 {
				in, out := dir[0], dir[1]
				if rng.Intn(8) == 0 {
					in, out = out, in
				}
				amt := uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
				amt.Rsh(&amt, uint(256-rng.Intn(100)))
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: amt}, TokenOut: out}
				want, wantErr := calcOutRecovered(sim, param)
				got, gotErr := calcOutRecovered(q, param)
				quotes++
				if wantErr != nil {
					failed++
				}
				if fmt.Sprint(wantErr) != fmt.Sprint(gotErr) || !reflect.DeepEqual(want, got) {
					t.Fatalf("%s %s->%s: CalcAmtOut %+v, %v; amount-out quoter %+v, %v", amt.Dec(), in, out, want, wantErr,
						got, gotErr)
				}
			}
			for _, l := range q.(*SwapCheckpoints).walks {
				if l != nil {
					marks += len(l.marks) - 1
				}
			}
		}
	}
	t.Logf("%d quotes, %d errors, %d marks past the pools' own states", quotes, failed, marks)
	require.Greater(t, quotes-failed, quotes/4)
	require.Greater(t, marks, 500*rounds/300)
}
