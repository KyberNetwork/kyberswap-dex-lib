package limitorder

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// randLOAmount is a random amount below 10^(1 to maxExp).
func randLOAmount(rng *rand.Rand, maxExp int) *uint256.Int {
	bound := new(uint256.Int).Exp(uint256.NewInt(10), uint256.NewInt(uint64(1+rng.Intn(maxExp))))
	z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
	return z.Mod(z, bound)
}

// randUpTo is a random amount up to and including n.
func randUpTo(rng *rand.Rand, n *uint256.Int) *uint256.Int {
	z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
	return z.Mod(z, new(uint256.Int).AddUint64(n, 1))
}

// randomLOPool is a pool of tokens a and b whose orders vary in size, fill, fee, maker and allowed
// sender, with the limits a quote may come with.
func randomLOPool(t *testing.T, rng *rand.Rand, id int) (*PoolSimulator, []pool.SwapLimit) {
	t.Helper()
	makers := []string{"m0", "m1", "m2", "m3", "m4"}[:1+rng.Intn(5)]
	senders := []string{"", "0x00000000000000000000000000000000000000a1", "0x00000000000000000000000000000000000000a2"}
	scale := 1 + rng.Intn(24)
	nextID := int64(1)
	var sides [2][]string
	for side := range 2 {
		n := rng.Intn(40)
		if rng.Intn(10) == 0 {
			n = 200 + rng.Intn(400)
		}
		makerAsset, takerAsset := "b", "a" // Buy: a in, b out
		if side == 1 {
			makerAsset, takerAsset = "a", "b"
		}
		for range n {
			making, taking := randLOAmount(rng, scale), randLOAmount(rng, scale)
			if taking.IsZero() && rng.Intn(2) == 0 {
				taking.SetOne()
			}
			fields := []string{
				fmt.Sprintf(`"id":%d`, nextID), fmt.Sprintf(`"orderHash":"h%d"`, nextID),
				fmt.Sprintf(`"maker":%q`, makers[rng.Intn(len(makers))]),
				fmt.Sprintf(`"makerAsset":%q,"takerAsset":%q`, makerAsset, takerAsset),
				`"makingAmount":` + making.Dec(), `"takingAmount":` + taking.Dec(), `"filledTakingAmount":0`,
			}
			nextID++
			switch rng.Intn(4) {
			case 0:
				fields = append(fields, `"filledMakingAmount":0`)
			case 1:
				fields = append(fields, `"filledMakingAmount":`+randUpTo(rng, making).Dec())
			case 2:
				fields = append(fields, `"filledMakingAmount":`+new(uint256.Int).AddUint64(making, uint64(rng.Intn(3))).Dec())
			default:
				fields = append(fields, `"filledMakingAmount":0`, `"availableMakingAmount":`+randUpTo(rng, making).Dec())
			}
			if rng.Intn(2) == 0 {
				fields = append(fields, fmt.Sprintf(`"makerTokenFeePercent":%d,"isTakerAssetFee":%t`,
					rng.Intn(1001), rng.Intn(2) == 0))
			}
			if rng.Intn(3) == 0 {
				fields = append(fields, `"feeConfig":`+strconv.FormatInt(rng.Int63(), 10))
			}
			if rng.Intn(6) == 0 {
				fields = append(fields, fmt.Sprintf(`"allowedSenders":%q`, senders[1+rng.Intn(2)]))
			}
			sides[side] = append(sides[side], "{"+strings.Join(fields, ",")+"}")
		}
	}
	extra := fmt.Sprintf(`{"BuyOrders":[%s],"SellOrders":[%s]}`, strings.Join(sides[0], ","), strings.Join(sides[1], ","))
	p, err := NewPoolSimulator(entity.Pool{
		Address: fmt.Sprint("lo", id), Exchange: "limit-order", Type: "limit-order",
		Tokens:   []*entity.PoolToken{{Address: "a"}, {Address: "b"}},
		Reserves: []string{"0", "0"}, Extra: extra,
	})
	if err != nil {
		t.Fatal(err)
	}

	balances := func() map[string]*uint256.Int {
		m := map[string]*uint256.Int{}
		for _, mk := range makers {
			for _, asset := range []string{"a", "b"} {
				if rng.Intn(6) == 0 {
					continue // no balance
				}
				m[NewMakerAndAsset(mk, asset)] = randLOAmount(rng, scale+1)
			}
		}
		return m
	}
	inv := swaplimit.NewInventory("lo", balances())
	limits := []pool.SwapLimit{nil, inv, swaplimit.NewInventory("lo", balances()),
		swaplimit.NewInventoryWithAllowedSenders("lo", balances(), senders[1+rng.Intn(2)]),
		inv.Clone()}
	return p, limits
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random pools through the amount-out quoter and through the pool's IPoolSim
// adapter, both ways and with a varied limit: every result, swap info and error must be the same.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var amounts []*uint256.Int
	for x := 1.0; x < 1e30; x *= 1.3 {
		amounts = append(amounts, uint256.MustFromDecimal(strconv.FormatFloat(x, 'f', 0, 64)))
	}
	quotes, failed, marked := 0, 0, 0
	for id := range testutil.Rounds(400) {
		p, limits := randomLOPool(t, rng, id)
		sim := pool.AsIPoolSim(p)
		for _, dir := range [][2]string{{"a", "b"}, {"b", "a"}} {
			q := pool.NewAmtOutQuoter(sim, dir[0], dir[1])
			if q == nil {
				t.Fatal("no amount-out quoter")
			}
			amts := append([]*uint256.Int{new(uint256.Int), new(uint256.Int).SetAllOne()}, amounts...)
			for range 60 {
				amts = append(amts, randLOAmount(rng, 30))
			}
			rng.Shuffle(len(amts), func(i, j int) { amts[i], amts[j] = amts[j], amts[i] })
			// one limit for most of the curve, as a curve is built; now and then another
			limit := limits[rng.Intn(len(limits))]
			for _, a := range amts {
				l := limit
				if rng.Intn(8) == 0 {
					l = limits[rng.Intn(len(limits))]
				}
				in, out := dir[0], dir[1]
				if rng.Intn(50) == 0 {
					out = "c"
				}
				if rng.Intn(50) == 0 {
					in, out = out, in // the quoter's other direction
				}
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *a}, TokenOut: out, Limit: l}
				want, wantErr := sim.CalcAmtOut(param)
				got, gotErr := q.CalcAmtOut(param)
				quotes++
				if wantErr != nil {
					failed++
				}
				if fmt.Sprint(wantErr) != fmt.Sprint(gotErr) {
					t.Fatalf("pool %d %v amount %v: error %v, want %v", id, dir, a, gotErr, wantErr)
				}
				if !reflect.DeepEqual(got, want) {
					g, _ := json.Marshal(got)
					w, _ := json.Marshal(want)
					t.Fatalf("pool %d %s->%s amount %v limit %T:\n got %s\nwant %s", id, in, out, a, l, g, w)
				}
			}
			marked += len(q.(*SwapCheckpoints).marks)
		}
	}
	t.Logf("%d quotes, %d of them errors", quotes, failed)
	t.Logf("the walks marked %d orders", marked)
}
