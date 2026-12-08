package two

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// goldenDigest was recorded from the implementation that allocated a new big.Int per Newton operation.
// The rewrite that reuses scratch values must return the same amounts, fees and errors.
const goldenDigest = "6293d1016ef72ff2554437e0008ef1f76a9f86f092a8cc4a303c22bfcc6c0cd2"

func equivalencePool(t testing.TB) *PoolSimulator {
	p, err := NewPoolSimulator(entity.Pool{
		Reserves:    entity.PoolReserves{"2575977394749099472751", "1447320191806527553931"},
		Tokens:      []*entity.PoolToken{{Address: "A"}, {Address: "B"}},
		Extra:       `{"A":"200000000","D":"4344269418800893049364","gamma":"100000000000000","priceScale":"1250033866036595049","lastPrices":"1241874208010789089","priceOracle":"1199834141509881054","feeGamma":"5000000000000000","midFee":"10000000","outFee":"90000000","futureAGammaTime":0,"futureAGamma":"68056473384187692692674921486353742291200000000","initialAGammaTime":0,"initialAGamma":"68056473384187692692674921486353742291200000000","lastPricesTimestamp":1686876995,"lpSupply":"1894549993474267797965","xcpProfit":"1034188512253919548","virtualPrice":"1025462529694819838","allowedExtraProfit":"10000000000","adjustmentStep":"5500000000000","maHalfTime":"600"}`,
		StaticExtra: `{"lpToken":"LP","precisionMultipliers":["1","1"]}`,
	})
	require.NoError(t, err)
	return p
}

func TestCalcAmountOutEquivalence(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	h := sha256.New()
	p := equivalencePool(t)
	for i := range 3000 {
		in, out := []string{"A", "B"}[i%2], []string{"B", "A"}[i%2]
		amt := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(1+rng.Intn(90))))
		res, err := p.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: in, Amount: amt}, TokenOut: out})
		if err != nil {
			_, _ = fmt.Fprintln(h, "err", err)
			continue
		}
		_, _ = fmt.Fprintln(h, res.TokenAmountOut.Amount, res.Fee.Amount, res.Gas)
	}
	// newtonY on arbitrary inputs, including ones that fail its safety checks or do not converge
	big10 := func(e int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(e)), nil) }
	rnd := func(lo, hi int) *big.Int { // log-uniform in [10^lo, 10^hi)
		v := new(big.Int).Rand(rng, new(big.Int).Sub(big10(hi), big10(lo)))
		return v.Add(v, big10(lo))
	}
	for range 3000 {
		D := rnd(17, 25)
		x := []*big.Int{new(big.Int).Div(new(big.Int).Mul(D, rnd(1, 2)), big10(2)), new(big.Int).Div(new(big.Int).Mul(D, rnd(1, 2)), big10(2))}
		ann, gamma := rnd(4, 9), rnd(10, 16)
		y, err := newtonY(ann, gamma, x, D, rng.Intn(2))
		_, _ = fmt.Fprintln(h, y, err)
	}
	got := fmt.Sprintf("%x", h.Sum(nil))
	if goldenDigest == "" {
		t.Fatalf("record digest: %s", got)
	}
	require.Equal(t, goldenDigest, got)
}

func BenchmarkCalcAmountOut(b *testing.B) {
	p := equivalencePool(b)
	param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "A", Amount: new(big.Int).Mul(big.NewInt(10), big.NewInt(1e18))}, TokenOut: "B"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := p.CalcAmountOut(param); err != nil {
			b.Fatal(err)
		}
	}
}
