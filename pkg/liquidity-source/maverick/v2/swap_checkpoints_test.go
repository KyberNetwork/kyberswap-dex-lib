package maverickv2

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func calcOutRecovered(q pool.IAmtOutQuoter, p pool.CalcAmtOutParams) (r *pool.CalcAmtOutResult, err error) {
	defer func() {
		if x := recover(); x != nil {
			r, err = nil, fmt.Errorf("panic: %v", x)
		}
	}()
	return q.CalcAmtOut(p)
}

// randomAmtOutQuoterPool is one of the sample pools with its fees, protocol fee, decimals and active tick drawn
// from rng.
func randomAmtOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	files := []string{"arb_pool_19d6.json", "ezeth_weth_707e.json", "mavweth.json", "pool_data.json"}
	data, err := os.ReadFile("./data/" + files[rng.Intn(len(files))])
	require.NoError(t, err)
	var ep entity.Pool
	require.NoError(t, json.Unmarshal(data, &ep))
	var extra map[string]any
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &extra))
	if rng.Intn(2) == 0 {
		extra["feeAIn"] = rng.Int63n(1e16)
		extra["feeBIn"] = rng.Int63n(1e16)
	}
	if rng.Intn(3) == 0 {
		extra["protocolFeeRatio"] = rng.Intn(256)
	}
	if rng.Intn(3) == 0 {
		if at, ok := extra["activeTick"].(float64); ok {
			extra["activeTick"] = int(at) + rng.Intn(21) - 10
		}
	}
	b, err := json.Marshal(extra)
	require.NoError(t, err)
	ep.Extra = string(b)
	for _, tk := range ep.Tokens {
		if rng.Intn(4) == 0 {
			tk.Decimals = uint8([]int{0, 6, 8, 18}[rng.Intn(4)])
		}
	}
	p, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return p
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random states of the sample pools through the amount-out quoter and through
// the pool's IPoolSim adapter, in a random order and both ways on one quoter: every result, swap info and error must be
// the same.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(3))
	var quotes, failed, marks int
	for range 200 {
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
	require.Greater(t, marks, 1000)
}
