package forteamm

import (
	"encoding/json"
	"fmt"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	tokX = "0x70d75ae4b40ac5a8e1f2abe888978ba28329c00f"
	tokY = "0x833589fcd6eddb6e08f4c7c32d4f71b54bda02913"
)

// State of Base pool 0x01503144dF3214d54bcdfbcE372C2fb6244A2e9f at block 71926379.
func fixturePool(t testing.TB, lpFee, protocolFee uint16) *PoolSimulator {
	extra, err := json.Marshal(map[string]any{
		"x":     "57669888194366464517598830424248860356651788361196464401678821540523903684518",
		"b":     "57578012146997988532460498954210228593871807412449323785361476585482220071245",
		"c":     "57620416476552669756370498094228058638187304266816963754460227577053401762028",
		"bigC":  "57676955582625578054917163614251832030747229448060142109074210214937580652430",
		"xMin":  "57669888194366464517598830424248860356620185617676106974211061416164115262262",
		"xMax":  "57684022970884691592235496804254803704745805478722080549575069125236986991159",
		"v":     "57627483864811783293688831284231030312297066829488963498594307861360086614016",
		"lpFee": lpFee, "protocolFee": protocolFee,
	})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address: "0x01503144df3214d54bcdfbce372c2fb6244a2e9f", Exchange: "forte-amm", Type: DexType,
		Reserves: entity.PoolReserves{"9273042256652654857958931", "1071275"},
		Tokens:   []*entity.PoolToken{{Address: tokX, Decimals: 18, Swappable: true}, {Address: tokY, Decimals: 6, Swappable: true}},
		Extra:    string(extra),
	})
	require.NoError(t, err)
	return sim
}

// Expected values are ALTBCPool.simSwap results on the same block (0 fee pool).
func TestCalcAmountOut_MatchesChain(t *testing.T) {
	sim := fixturePool(t, 0, 0)
	cases := []struct {
		in    string
		xToY  bool
		wantO string // empty: must fail
	}{
		{"1", true, ""}, {"1000000000000", true, ""},
		{"1000000000000000000", true, "58031"},
		{"1000000000000000000000", true, "57988970"},
		{"100000000000000000000000", true, "5374374272"},
		{"1000000000000000000000000", true, ""}, // XOutOfBounds
		{"1", false, "17231916082617"},
		{"100", false, "1723191606089512"},
		{"10000", false, "172319138886860786"},
		{"1000000", false, "17231696673312742760"},
		{"10000000", false, "172297224903105441576"},
		{"100000000", false, "1721003027100026547357"},
		{"1000000000", false, "17017916864004325061488"},
	}
	for _, c := range cases {
		in, out := tokY, tokX
		if c.xToY {
			in, out = tokX, tokY
		}
		amt, _ := new(big.Int).SetString(c.in, 10)
		res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: in, Amount: amt}, TokenOut: out})
		name := fmt.Sprintf("%s/%v", c.in, c.xToY)
		if c.wantO == "" {
			require.Error(t, err, name)
			continue
		}
		require.NoError(t, err, name)
		require.Equal(t, c.wantO, res.TokenAmountOut.Amount.String(), name)
	}
}

func TestUpdateBalance_SecondSwapMovesPrice(t *testing.T) {
	sim := fixturePool(t, 0, 0)
	amt := big.NewInt(1_000_000)
	p := testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: tokY, Amount: amt}, TokenOut: tokX}
	r1, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(p)
	require.NoError(t, err)
	clone := sim.CloneState().(*PoolSimulator)
	testutil.LegacySim{IPoolSim: clone}.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: p.TokenAmountIn, TokenAmountOut: *r1.TokenAmountOut, SwapInfo: r1.SwapInfo})
	r2, err := testutil.LegacySim{IPoolSim: clone}.CalcAmountOut(p)
	require.NoError(t, err)
	require.True(t, r2.TokenAmountOut.Amount.Cmp(r1.TokenAmountOut.Amount) < 0)
	again, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(p) // original untouched
	require.NoError(t, err)
	require.Equal(t, r1.TokenAmountOut.Amount, again.TokenAmountOut.Amount)
}

func TestCalcAmountIn(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: fixturePool(t, 30, 0)}, 16)
}

func TestFeesPaused(t *testing.T) {
	sim := fixturePool(t, 30, 5)
	sim.paused = true
	_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokY, Amount: big.NewInt(1_000_000)}, TokenOut: tokX})
	require.ErrorIs(t, err, ErrPoolPaused)
}

// WETH/USDT pool 0x02571e761F3f642361D05b7730b26e36D4f6587f at block 71927765 (lpFee 4 bps):
// the fee path (+1 rounding, minimum input) against ALTBCPool.simSwap.
func TestCalcAmountOut_WithFeeMatchesChain(t *testing.T) {
	extra, err := json.Marshal(map[string]any{
		"x":     "57648686029589123905643830854239945334436728314005253477467463471597489802420",
		"b":     "57634551253070896831007164474234001986316904130405463836365951612176930234967",
		"c":     "57655753417848237442962164044242917008492468663813056178169059649519826490804",
		"bigC":  "57648686029589123905643830854239945334429426063933523898223119644490188686146",
		"xMin":  "57634551253070896831007164474234001986326796305002118855295049177081483827047",
		"xMax":  "57648686029589123905643830854239945334453758892066318092116651260443690392748",
		"v":     "57648686029589123905643830854239945334487078321202406102035567135775598051328",
		"lpFee": 4,
	})
	require.NoError(t, err)
	weth, usdt := "0x4200000000000000000000000000000000000006", "0xfde4c96c8593536e31f229ea8f37b2ada2699bb2"
	sim, err := NewPoolSimulator(entity.Pool{
		Address: "0x02571e761f3f642361d05b7730b26e36d4f6587f", Exchange: "forte-amm", Type: DexType,
		Reserves: entity.PoolReserves{"170305780610646146491", "209310321550"},
		Tokens:   []*entity.PoolToken{{Address: weth, Decimals: 18, Swappable: true}, {Address: usdt, Decimals: 6, Swappable: true}},
		Extra:    string(extra),
	})
	require.NoError(t, err)
	cases := []struct {
		in, want string
		xToY     bool
	}{
		{"1000000000000", "1429", true}, // 1 wei of fee is taken
		{"1000000000000000", "1429520", true},
		{"1000000000000000000", "1428304534", true},
		{"10000000000000000000", "14173381871", true},
		{"2", "699254217", false},
		{"5", "2797016870", false},
		{"1000", "698554963086", false},
		{"1000000", "698973400341189", false},
		{"10000000000", "6948590238764911336", false},
		{"1", "", false},             // below minimum input with a fee
		{"1000000000000", "", false}, // DnTooLarge
	}
	for _, c := range cases {
		in, out := usdt, weth
		if c.xToY {
			in, out = weth, usdt
		}
		amt, _ := new(big.Int).SetString(c.in, 10)
		res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: in, Amount: amt}, TokenOut: out})
		if c.want == "" {
			require.Error(t, err, c.in)
			continue
		}
		require.NoError(t, err, c.in)
		require.Equal(t, c.want, res.TokenAmountOut.Amount.String(), c.in)
	}
}
