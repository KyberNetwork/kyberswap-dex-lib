package composablestable

import (
	"fmt"
	"math/rand"
	"reflect"
	"strconv"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// outQuoterPoolJSON is a 3-coin composable stable pool with its BPT at index 1, from the CalcAmountIn tests.
const outQuoterPoolJSON = `{"address":"0x79c58f70905f734641735bc61e45c19dd9ad60bc","reserveUsd":1143324.9804121545,"amplifiedTvl":1143324.9804121545,"exchange":"balancer-v2-composable-stable","type":"balancer-v2-composable-stable","timestamp":1712718393,"reserves":["279496786025154287762267","2596148429569910245264763596342291","253647851077","610180343310"],"tokens":[{"address":"0x6b175474e89094c44da98b954eedeac495271d0f","swappable":true},{"address":"0x79c58f70905f734641735bc61e45c19dd9ad60bc","swappable":true},{"address":"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48","swappable":true},{"address":"0xdac17f958d2ee523a2206206994597c13d831ec7","swappable":true}],"extra":"{\"canNotUpdateTokenRates\":false,\"scalingFactors\":[\"1000000000000000000\",\"1000000000000000000\",\"1000000000000000000000000000000\",\"1000000000000000000000000000000\"],\"bptTotalSupply\":\"2596148430699200833573624981511145\",\"amp\":\"5000000\",\"lastJoinExit\":{\"lastJoinExitAmplification\":\"5000000\",\"lastPostJoinExitInvariant\":\"1143300320131453789392387\"},\"rateProviders\":[\"0x0000000000000000000000000000000000000000\",\"0x0000000000000000000000000000000000000000\",\"0x0000000000000000000000000000000000000000\",\"0x0000000000000000000000000000000000000000\"],\"tokenRateCaches\":[{\"rate\":null,\"oldRate\":null,\"duration\":null,\"expires\":null},{\"rate\":null,\"oldRate\":null,\"duration\":null,\"expires\":null},{\"rate\":null,\"oldRate\":null,\"duration\":null,\"expires\":null},{\"rate\":null,\"oldRate\":null,\"duration\":null,\"expires\":null}],\"swapFeePercentage\":\"100000000000000\",\"protocolFeePercentageCache\":{\"0\":\"0\",\"2\":\"0\"},\"isTokenExemptFromYieldProtocolFee\":[false,false,false,false],\"isExemptFromYieldProtocolFee\":false,\"inRecoveryMode\":false,\"paused\":false}","staticExtra":"{\"poolId\":\"0x79c58f70905f734641735bc61e45c19dd9ad60bc0000000000000000000004e7\",\"poolType\":\"ComposableStable\",\"poolTypeVer\":3,\"bptIndex\":1,\"scalingFactors\":[\"1000000000000000000\",\"1000000000000000000\",\"1000000000000000000000000000000\",\"1000000000000000000000000000000\"],\"vault\":\"0xba12222222228d8ba445958a75a0704d566bf2c8\"}","blockNumber":19622438}`

// randomAmtOutQuoterPool is outQuoterPoolJSON with its coins' balances, amp, fees and token rates drawn from
// rng: some balances tiny or empty, some coins with a rate and a yield fee, and some pools paused.
func randomAmtOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	var ep entity.Pool
	if err := json.Unmarshal([]byte(outQuoterPoolJSON), &ep); err != nil {
		t.Fatal(err)
	}
	var extra map[string]any
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		t.Fatal(err)
	}
	var static map[string]any
	if err := json.Unmarshal([]byte(ep.StaticExtra), &static); err != nil {
		t.Fatal(err)
	}
	dec := []int{18, 18, 6, 6}
	for i := range ep.Reserves {
		if i == 1 {
			continue
		}
		r := new(uint256.Int).Mul(uint256.NewInt(1+uint64(rng.Int63n(1_000_000_000))),
			new(uint256.Int).Exp(uint256.NewInt(10), uint256.NewInt(uint64(dec[i]+rng.Intn(4)))))
		if rng.Intn(30) == 0 {
			r.SetUint64(uint64(rng.Intn(3)))
		}
		ep.Reserves[i] = r.Dec()
	}
	amp := []int64{1000, 50_000, 200_000, 5_000_000}[rng.Intn(4)]
	extra["amp"] = fmt.Sprint(amp)
	if rng.Intn(2) == 0 {
		extra["lastJoinExit"] = map[string]any{
			"lastJoinExitAmplification": fmt.Sprint([]int64{1000, 50_000, 200_000, 5_000_000}[rng.Intn(4)]),
			"lastPostJoinExitInvariant": new(uint256.Int).Mul(uint256.NewInt(1+uint64(rng.Int63n(1_000_000_000))), uint256.NewInt(1e15)).Dec(),
		}
	}
	extra["swapFeePercentage"] = fmt.Sprint(rng.Int63n(1e16))
	extra["protocolFeePercentageCache"] = map[string]any{"0": fmt.Sprint(rng.Int63n(5e17)), "2": fmt.Sprint(rng.Int63n(5e17))}
	caches := extra["tokenRateCaches"].([]any)
	providers := extra["rateProviders"].([]any)
	exempt := extra["isTokenExemptFromYieldProtocolFee"].([]any)
	for i := range caches {
		if i == 1 || rng.Intn(3) != 0 {
			continue
		}
		rate := uint256.NewInt(1e18 + uint64(rng.Int63n(3e17)))
		caches[i] = map[string]any{"rate": rate.Dec(), "oldRate": "1000000000000000000", "duration": "21600", "expires": "99999999999"}
		providers[i] = "0x0000000000000000000000000000000000000001"
		exempt[i] = rng.Intn(2) == 0
	}
	extra["isExemptFromYieldProtocolFee"] = rng.Intn(4) == 0
	extra["paused"] = rng.Intn(20) == 0
	static["poolTypeVer"] = 1 + rng.Intn(5)
	b, _ := json.Marshal(extra)
	ep.Extra = string(b)
	b, _ = json.Marshal(static)
	ep.StaticExtra = string(b)
	p, err := NewPoolSimulator(ep)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func outQuoterAmounts(rng *rand.Rand) []*uint256.Int {
	var out []*uint256.Int
	for x := 1.0; x < 1e30; x *= 1.5 {
		out = append(out, uint256.MustFromDecimal(strconv.FormatFloat(x, 'f', 0, 64)))
	}
	for range 40 {
		z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
		out = append(out, z.Rsh(z, uint(255-rng.Intn(100))))
	}
	return out
}

func calcOutRecovered(q pool.IAmtOutQuoter, p pool.CalcAmtOutParams) (r *pool.CalcAmtOutResult, err error) {
	defer func() {
		if x := recover(); x != nil {
			r, err = nil, fmt.Errorf("panic: %v", x)
		}
	}()
	return q.CalcAmtOut(p)
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random pools through the amount-out quoter and through CalcAmtOut,
// for every pair of coins and the BPT: every result and error must be the same.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(7))
	var quotes, failed int
	for range testutil.Rounds(150) {
		p := randomAmtOutQuoterPool(t, rng)
		toks := append(p.GetTokens(), "unknown")
		for _, in := range toks {
			for _, out := range toks {
				q := pool.NewAmtOutQuoter(p, in, out)
				if q == nil {
					t.Fatal("no amount-out quoter")
				}
				for _, amt := range outQuoterAmounts(rng) {
					param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *amt}, TokenOut: out}
					want, wantErr := calcOutRecovered(p, param)
					got, gotErr := calcOutRecovered(q, param)
					quotes++
					if wantErr != nil {
						failed++
					}
					if fmt.Sprint(wantErr) != fmt.Sprint(gotErr) || !reflect.DeepEqual(want, got) {
						t.Fatalf("%s->%s %v: CalcAmtOut %+v, %v; amount-out quoter %+v, %v", in, out, amt, want, wantErr, got, gotErr)
					}
				}
			}
		}
	}
	t.Logf("%d quotes, %d of them errors", quotes, failed)
}
