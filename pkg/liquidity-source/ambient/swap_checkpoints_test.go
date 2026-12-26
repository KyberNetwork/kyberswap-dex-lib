package ambient

import (
	"fmt"
	"math/big"
	"math/rand"
	"reflect"
	"sort"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func randAmbientAmount(rng *rand.Rand, maxExp int) *big.Int {
	e := big.NewInt(int64(1 + rng.Intn(maxExp)))
	return new(big.Int).Rand(rng, new(big.Int).Exp(big.NewInt(10), e, nil))
}

// randomAmbientPool is the WETH/PEPE test pool with its curve, fees, ticks, levels and tick window
// drawn at random.
func randomAmbientPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(pepePepePoolJSON), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	st := sim.state

	tickSize := int32([]int{1, 4, 16, 64}[rng.Intn(4)])
	st.PoolParams = PoolParams{FeeRate: uint16(rng.Intn(10001)), ProtocolTake: uint8(rng.Intn(256)),
		TickSize: uint16(tickSize)}
	if rng.Intn(4) == 0 {
		st.PoolParams.ProtocolTake = 0
	}
	mid := int32(rng.Intn(400000) - 200000)
	st.Curve.PriceRoot = GetSqrtRatioAtTick(mid + int32(rng.Intn(64)))
	st.Curve.AmbientSeeds.SetFromBig(randAmbientAmount(rng, 24))
	if rng.Intn(3) == 0 {
		st.Curve.AmbientSeeds.Clear()
	}
	st.Curve.ConcLiq.SetFromBig(randAmbientAmount(rng, 24))
	if rng.Intn(3) == 0 {
		st.Curve.ConcLiq.Clear()
	}
	st.Curve.SeedDeflator = rng.Uint64() >> uint(rng.Intn(64))
	st.Curve.ConcGrowth = rng.Uint64() >> uint(rng.Intn(64))

	n := rng.Intn(60)
	if rng.Intn(8) == 0 {
		n = 300 + rng.Intn(500)
	}
	span := int32(1 + rng.Intn(20000))
	seen := map[int32]bool{}
	st.ActiveTicks, st.Levels = nil, nil
	for range n {
		tk := (mid + int32(rng.Intn(int(2*span+1))) - span) / tickSize * tickSize
		if seen[tk] {
			continue
		}
		seen[tk] = true
		st.ActiveTicks = append(st.ActiveTicks, tk)
	}
	sort.Slice(st.ActiveTicks, func(i, j int) bool { return st.ActiveTicks[i] < st.ActiveTicks[j] })
	for _, tk := range st.ActiveTicks {
		var lvl BookLevel
		if rng.Intn(2) == 0 {
			lvl.BidLots.SetFromBig(randAmbientAmount(rng, 18))
		}
		if rng.Intn(2) == 0 {
			lvl.AskLots.SetFromBig(randAmbientAmount(rng, 18))
		}
		if rng.Intn(10) == 0 {
			lvl.AskLots.Or(&lvl.AskLots, uint256.NewInt(1)) // knockout bit
		}
		if rng.Intn(20) != 0 {
			st.Levels = append(st.Levels, TrackedLevel{Tick: tk, Level: lvl})
		}
	}
	switch rng.Intn(3) {
	case 0:
		st.MinTick, st.MaxTick = 0, 0
	case 1:
		st.MinTick, st.MaxTick = mid-span-int32(rng.Intn(5000)), mid+span+int32(rng.Intn(5000))
	default:
		st.MinTick, st.MaxTick = mid-int32(rng.Intn(3000)), mid+int32(rng.Intn(3000))
	}
	for i := range sim.Info.Reserves {
		sim.Info.Reserves[i] = randAmbientAmount(rng, 40)
	}
	return sim
}

func ambientCalc(q pool.IAmtOutQuoter, p pool.CalcAmtOutParams) (r *pool.CalcAmtOutResult, err error) {
	defer func() {
		if x := recover(); x != nil {
			r, err = nil, fmt.Errorf("panic: %v", x)
		}
	}()
	return q.CalcAmtOut(p)
}

func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var amounts []uint256.Int
	for x := 1.0; x < 1e40; x *= 1.3 {
		v, _ := new(big.Float).SetFloat64(x).Int(nil)
		amounts = append(amounts, *uint256.MustFromBig(v))
	}
	quotes, marks := 0, 0
	rounds := testutil.Rounds(400)
	for id := range rounds {
		p := randomAmbientPool(t, rng)
		sim := pool.AsIPoolSim(p)
		toks := sim.GetTokens()
		limit := pool.SwapLimit(nil)
		if rng.Intn(3) == 0 {
			limit = swaplimit.NewInventory("ambient", map[string]*uint256.Int{
				p.ambientToken(0): uint256.MustFromBig(randAmbientAmount(rng, 30)),
				p.ambientToken(1): uint256.MustFromBig(randAmbientAmount(rng, 30))})
		}
		for _, dir := range [][2]string{{toks[0], toks[1]}, {toks[1], toks[0]}} {
			q := pool.NewAmtOutQuoter(sim, dir[0], dir[1])
			require.NotNil(t, q)
			amts := append([]uint256.Int{{}, {1}, {0, 0, 0, 1 << 63}}, amounts...)
			for range 60 {
				amts = append(amts, *uint256.MustFromBig(randAmbientAmount(rng, 40)))
			}
			rng.Shuffle(len(amts), func(i, j int) { amts[i], amts[j] = amts[j], amts[i] })
			for _, a := range amts {
				out := dir[1]
				if rng.Intn(50) == 0 {
					out = dir[0]
				}
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: dir[0], Amount: a},
					TokenOut: out, Limit: limit}
				want, wantErr := ambientCalc(sim, param)
				got, gotErr := ambientCalc(q, param)
				quotes++
				if (wantErr == nil) != (gotErr == nil) || wantErr != nil && wantErr.Error() != gotErr.Error() {
					t.Fatalf("pool %d %v amount %v: error %v, want %v", id, dir, a.Dec(), gotErr, wantErr)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("pool %d %v amount %v:\n got %+v\nwant %+v", id, dir, a.Dec(), got, want)
				}
			}
			marks += len(q.(*SwapCheckpoints).marks)
		}
	}
	t.Logf("%d quotes, %d marks", quotes, marks)
	require.Greater(t, marks, 5000*rounds/400)
}
