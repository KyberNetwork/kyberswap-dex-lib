package ekubov3

import (
	"math/big"
	"math/rand"
	"reflect"
	"sort"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/pools"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func randomAmtOutQuoterPool(rng *rand.Rand) *PoolSimulator {
	spacing := []int32{1, 10, 50, 100, 1000, 4988}[rng.Intn(6)]
	active := int32(rng.Intn(20_000_000) - 10_000_000)
	span := spacing * int32(20+rng.Intn(300))
	aligned := func(t int32) int32 { return t - ((t%spacing)+spacing)%spacing }

	deltas := map[int32]*big.Int{}
	liquidity := new(big.Int)
	for n := rng.Intn(10); n > 0; n-- {
		lo := aligned(active - int32(rng.Intn(int(span))))
		hi := lo + spacing*int32(1+rng.Intn(int(2*span/spacing)))
		if rng.Intn(3) == 0 {
			lo = aligned(active + 1 + int32(rng.Intn(int(span))))
			hi = lo + spacing*int32(1+rng.Intn(50))
		}
		l := new(big.Int).Lsh(big.NewInt(1+rng.Int63n(1<<30)), uint(rng.Intn(80)))
		for t, d := range map[int32]*big.Int{lo: l, hi: new(big.Int).Neg(l)} {
			if deltas[t] == nil {
				deltas[t] = new(big.Int)
			}
			deltas[t].Add(deltas[t], d)
		}
		if lo <= active && active < hi {
			liquidity.Add(liquidity, l)
		}
	}
	var ticks []pools.Tick
	for t, d := range deltas {
		if d.Sign() != 0 {
			ticks = append(ticks, pools.Tick{Number: t, LiquidityDelta: int256.MustFromBig(d)})
		}
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i].Number < ticks[j].Number })
	activeIdx := -1
	for i, t := range ticks {
		if t.Number <= active {
			activeIdx = i
		}
	}
	bounds := [2]int32{math.MinTick, math.MaxTick}
	if rng.Intn(2) == 0 {
		bounds = [2]int32{aligned(active - span), aligned(active+span) + spacing}
	}
	sqrtRatio := math.ToSqrtRatio(active)
	if rng.Intn(2) == 0 { // between two ticks
		next := math.ToSqrtRatio(active + 1)
		sqrtRatio = new(uint256.Int).Add(sqrtRatio, next)
		sqrtRatio.Rsh(sqrtRatio, 1)
	}
	fee := rng.Uint64() % (1 << 58)
	extension := common.Address{}
	mev := rng.Intn(3) == 0
	if mev {
		extension = common.HexToAddress("0x0000000000000000000000000000000000000002")
	}
	key := pools.NewPoolKey(common.HexToAddress("0x0000000000000000000000000000000000000000"),
		common.HexToAddress("0x0000000000000000000000000000000000000001"),
		pools.NewPoolConfig(extension, fee, pools.NewConcentratedPoolTypeConfig(uint32(spacing))))
	state := pools.NewConcentratedPoolState(
		pools.NewConcentratedPoolSwapState(sqrtRatio, uint256.MustFromBig(liquidity), activeIdx), ticks, bounds, active)
	var ep pools.Pool = pools.NewConcentratedPool(key, state)
	if mev {
		ep = pools.NewMevCapturePool(key, state)
	}
	return &PoolSimulator{
		Pool:      pool.Pool{Info: pool.PoolInfo{Tokens: []string{"t0", "t1"}}},
		EkuboPool: ep,
	}
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random concentrated pools, with and without MEV capture, on both sides
// through an amount-out quoter and through CalcAmountOut, at amounts on a wide grid, at random, and around where each
// step of the quoter's walk is reached, in a shuffled order, and needs equal results and errors.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	quotes, valid := 0, 0
	for i := range testutil.Rounds(300) {
		p := randomAmtOutQuoterPool(rng)
		for _, in := range []string{"t0", "t1"} {
			out := map[string]string{"t0": "t1", "t1": "t0"}[in]
			sim := pool.AsIPoolSim(p)
			q := pool.NewAmtOutQuoter(sim, in, out)
			if q == nil {
				t.Fatal("no amount-out quoter")
			}
			other := pool.NewAmtOutQuoter(sim, out, in)
			var amounts []*big.Int
			for x := 1.0; x < 1e45; x *= 1.4 {
				a, _ := big.NewFloat(x).Int(nil)
				amounts = append(amounts, a)
			}
			for j := 0; j < 50; j++ {
				amounts = append(amounts, new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(rng.Intn(160)))))
			}
			// Around the amounts each step of a swap of more than the pool takes ends at.
			if big1, err := p.Quote(new(uint256.Int).Lsh(uint256.NewInt(1), 126), in == "t1"); err == nil {
				for _, f := range []float64{1e-6, 1e-3, 0.1, 0.5, 1} {
					a, _ := new(big.Float).Mul(new(big.Float).SetInt(big1.ConsumedAmount.ToBig()), big.NewFloat(f)).Int(nil)
					for d := int64(-2); d <= 2; d++ {
						amounts = append(amounts, new(big.Int).Add(a, big.NewInt(d)))
					}
				}
			}
			rng.Shuffle(len(amounts), func(a, b int) { amounts[a], amounts[b] = amounts[b], amounts[a] })
			for _, a := range amounts {
				amt, overflow := uint256.FromBig(a)
				if overflow || a.Sign() < 0 {
					continue
				}
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *amt}, TokenOut: out}
				want, errWant := sim.CalcAmtOut(param)
				got, errGot := q.CalcAmtOut(param)
				if !reflect.DeepEqual(errWant, errGot) {
					t.Fatalf("pool %d %s %s: errors %v, %v", i, in, a, errWant, errGot)
				}
				if !reflect.DeepEqual(want, got) {
					t.Fatalf("pool %d %s %s: results differ:\n%+v\n%+v", i, in, a, want, got)
				}
				// The quoter of the other direction quotes this one as the pool does.
				otherWant, otherErrWant := sim.CalcAmtOut(param)
				otherGot, otherErrGot := other.CalcAmtOut(param)
				if !reflect.DeepEqual(otherErrWant, otherErrGot) || !reflect.DeepEqual(otherWant, otherGot) {
					t.Fatalf("pool %d %s %s: the other direction's quoter differs:\n%+v %v\n%+v %v", i, in, a,
						otherWant, otherErrWant, otherGot, otherErrGot)
				}
				if errWant == nil {
					valid++
				}
				quotes++
			}
		}
	}
	t.Logf("%d quotes equal, %d with a result", quotes, valid)
}
