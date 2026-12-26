package bin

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
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func randomBinReserve(rng *rand.Rand) *uint256.Int {
	switch rng.Intn(12) {
	case 0:
		return new(uint256.Int)
	case 1:
		return uint256.NewInt(uint64(1 + rng.Intn(3)))
	case 2: // enough to overflow a bin's liquidity
		return new(uint256.Int).Lsh(uint256.NewInt(uint64(1+rng.Intn(1000))), uint(120+rng.Intn(20)))
	}
	return new(uint256.Int).Lsh(uint256.NewInt(uint64(1+rng.Int63n(1<<40))), uint(rng.Intn(50)))
}

// randomAmtOutQuoterPool is a bin pool around a random active bin, with bins of Y below it and of X above,
// some empty or missing, and fees, protocol fees and a hook fee drawn from rng.
func randomAmtOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	active := uint32(1<<23) + uint32(rng.Intn(2000)) - 1000
	var bins []Bin
	for id := active - uint32(rng.Intn(60)); id <= active+uint32(rng.Intn(60)); id++ {
		if rng.Intn(8) == 0 && id != active {
			continue // a missing bin
		}
		b := Bin{ID: id, ReserveX: new(uint256.Int), ReserveY: new(uint256.Int)}
		if id >= active {
			b.ReserveX = randomBinReserve(rng)
		}
		if id <= active {
			b.ReserveY = randomBinReserve(rng)
		}
		bins = append(bins, b)
	}
	if rng.Intn(30) == 0 {
		active += 5000 // not among the bins
	}
	extra := Extra{ActiveBinID: active, Bins: bins, ProtocolFee: uint32(rng.Intn(1001)) | uint32(rng.Intn(1001))<<12}
	if rng.Intn(5) == 0 {
		extra.HookSwapFee = uint32(1 + rng.Intn(10000))
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		t.Fatal(err)
	}
	staticExtra := StaticExtra{BinStep: []uint16{1, 10, 25, 100}[rng.Intn(4)], IsNative: [2]bool{rng.Intn(4) == 0, false}}
	staticBytes, err := json.Marshal(staticExtra)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPoolSimulator(entity.Pool{
		Address: "pool", Exchange: DexType, Type: DexType,
		Reserves: []string{"0", "0"},
		Tokens:   []*entity.PoolToken{{Address: "x"}, {Address: "y"}},
		SwapFee:  float64([]int{0, 100, 2500, 10000, 100000}[rng.Intn(5)]),
		Extra:    string(extraBytes), StaticExtra: string(staticBytes),
	}, []valueobject.ChainID{1, valueobject.ChainIDArc}[rng.Intn(2)])
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func outQuoterAmounts(rng *rand.Rand) []*uint256.Int {
	out := []*uint256.Int{new(uint256.Int)}
	for x := 1.0; x < 1e45; x *= 1.4 {
		out = append(out, uint256.MustFromDecimal(strconv.FormatFloat(x, 'f', 0, 64)))
	}
	for range 60 {
		z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
		out = append(out, z.Rsh(z, uint(255-rng.Intn(150))))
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
// both ways: every result, reserve change and error must be the same.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(7))
	var quotes, failed int
	for range testutil.Rounds(400) {
		p := randomAmtOutQuoterPool(t, rng)
		for _, pair := range [][2]string{{"x", "y"}, {"y", "x"}, {"x", "z"}} {
			q := pool.NewAmtOutQuoter(p, pair[0], pair[1])
			if q == nil {
				t.Fatal("no amount-out quoter")
			}
			amts := outQuoterAmounts(rng)
			rng.Shuffle(len(amts), func(i, j int) { amts[i], amts[j] = amts[j], amts[i] })
			for _, amt := range amts {
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: pair[0], Amount: *amt}, TokenOut: pair[1]}
				want, wantErr := calcOutRecovered(p, param)
				got, gotErr := calcOutRecovered(q, param)
				quotes++
				if wantErr != nil {
					failed++
				}
				if fmt.Sprint(wantErr) != fmt.Sprint(gotErr) || !reflect.DeepEqual(want, got) {
					t.Fatalf("%s->%s %v: CalcAmtOut %+v, %v; amount-out quoter %+v, %v", pair[0], pair[1], amt, want, wantErr, got, gotErr)
				}
			}
		}
	}
	t.Logf("%d quotes, %d of them errors", quotes, failed)
}
