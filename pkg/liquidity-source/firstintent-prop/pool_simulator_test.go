package firstintentprop

import (
	"math/big"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The answers of the pair's getAmountOut on chain at two blocks, for the same amounts. An empty value
// is an answer of 0: an output that rounds to 0, an input above the levels, an output above the room.
func TestPoolSimulator_CalcAmtOut_OnChain(t *testing.T) {
	t.Parallel()
	t.Run("block 144723283, price 2 seconds old", func(t *testing.T) {
		t.Parallel()
		testutil.TestCalcAmtOutIPoolSim(t, simulate(t, deployed()), map[int]map[int]map[string]string{
			0: {1: {
				"1":                         "",
				"2":                         "",
				"1000000":                   "",
				"1000000000":                "",
				"2561639301":                "",
				"1000000000000":             "388",
				"100000000000000":           "38854",
				"500000000000000":           "194274",
				"1000000000000000":          "388548",
				"3141592653589793":          "1220661",
				"10000000000000000":         "3885487",
				"12345678901234567":         "4796897",
				"20000000000000000":         "7770974",
				"30000000000000000":         "11656461",
				"49000000000000000":         "19038887",
				"49999999999999999":         "19427436",
				"50000000000000000":         "19427436",
				"50000000000000001":         "",
				"60000000000000000":         "",
				"100000000000000000":        "",
				"1000000000000000000":       "",
				"1000000000000000000000000": "",
			}},
			1: {0: {
				"1":             "2551201421",
				"2":             "5102402842",
				"3":             "7653604263",
				"100":           "255120142111",
				"389":           "992417352812",
				"391":           "997519755654",
				"407":           "1038338978392",
				"1000":          "2551201421110",
				"12345":         "31494581543610",
				"100000":        "255120142111062",
				"1000000":       "2551201421110626",
				"1234567":       "3149629084856282",
				"5000000":       "12756007105553133",
				"10000000":      "25512014211106266",
				"12000000":      "30614417053327519",
				"15000000":      "38268021316659399",
				"15550000":      "39671182098270243",
				"15680000":      "",
				"15760000":      "",
				"15900000":      "",
				"16000000":      "",
				"19000000":      "",
				"20000000":      "",
				"100000000":     "",
				"1000000000000": "",
			}},
		})
	})
	t.Run("block 144723529, price 3 seconds old", func(t *testing.T) {
		t.Parallel()
		c := deployed()
		c.block, c.timestamp = 144723529, 1798011340
		c.price.Mid, c.price.WrittenAt = big.NewInt(390370000), big.NewInt(1798011337)
		c.price.Bids, c.price.Asks = levels(456, 5), levels(400, 4)
		testutil.TestCalcAmtOutIPoolSim(t, simulate(t, c), map[int]map[int]map[string]string{
			0: {1: {
				"1":                         "",
				"2":                         "",
				"1000000":                   "",
				"1000000000":                "",
				"2561639301":                "",
				"1000000000000":             "388",
				"100000000000000":           "38853",
				"500000000000000":           "194265",
				"1000000000000000":          "388531",
				"3141592653589793":          "1220607",
				"10000000000000000":         "3885313",
				"12345678901234567":         "4796683",
				"20000000000000000":         "7770627",
				"30000000000000000":         "11655940",
				"49000000000000000":         "19038036",
				"49999999999999999":         "19426567",
				"50000000000000000":         "19426567",
				"50000000000000001":         "",
				"60000000000000000":         "",
				"100000000000000000":        "",
				"1000000000000000000":       "",
				"1000000000000000000000000": "",
			}},
			1: {0: {
				"1":             "2551085255",
				"2":             "5102170511",
				"3":             "7653255767",
				"100":           "255108525583",
				"389":           "992372164521",
				"391":           "997474335033",
				"407":           "1038291699126",
				"1000":          "2551085255839",
				"12345":         "31493147483336",
				"100000":        "255108525583936",
				"1000000":       "2551085255839366",
				"1234567":       "3149485671045839",
				"5000000":       "12755426279196834",
				"10000000":      "25510852558393668",
				"12000000":      "30613023070072402",
				"15000000":      "38266278837590502",
				"15550000":      "39669375728302154",
				"15680000":      "",
				"15760000":      "",
				"15900000":      "",
				"16000000":      "",
				"19000000":      "",
				"20000000":      "",
				"100000000":     "",
				"1000000000000": "",
			}},
		})
	})
}

// Four levels a side, the first of them partly taken since the writer last looked, a markup for the
// executor and a room above the levels.
func deepBook() *chain {
	c := deployed()
	c.price.Bids, c.price.Asks = levels(100, 2, 150, 3, 150, 4, 500, 10), levels(90, 2, 160, 3, 300, 4, 480, 10)
	c.taken.Bid = big.NewInt(80000000000000000 + 25000000000000000)
	c.taken.Ask = big.NewInt(79045494347568528 + 1)
	c.caller.Markup = 7
	for _, token := range []string{testTSLA, testUSDG} {
		c.room[token], c.inventory[token] = "1000000000000000000", "2000000000000000000"
	}
	return c
}

func TestPoolSimulator_CalcAmtIn(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]*chain{"deployed": deployed(), "deep book": deepBook()} {
		sim := simulate(t, c)
		for in := range 2 {
			tokenIn, tokenOut := sim.Info.Tokens[in], sim.Info.Tokens[1-in]
			out := func(amountIn *uint256.Int) *uint256.Int {
				res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: tokenIn, Amount: *amountIn}, TokenOut: tokenOut})
				if err != nil {
					return nil
				}
				return &res.TokenAmountOut.Amount
			}
			all, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: amt(tokenOut, "1000000000000000000000"), TokenIn: tokenIn})
			require.NoError(t, err, name)
			most := out(&all.TokenAmountIn.Amount)
			require.NotNil(t, most, name)
			require.Equal(t, uint256.MustFromDecimal("1000000000000000000000"),
				new(uint256.Int).Add(most, &all.RemainingTokenAmountOut.Amount), name)
			require.Nil(t, out(new(uint256.Int).AddUint64(&all.TokenAmountIn.Amount, 1)), "%s: %s takes more", name, tokenIn)

			// From one unit to all of it, the input is the smallest that covers the output.
			for want := uint256.NewInt(1); !want.Gt(most); want = new(uint256.Int).AddUint64(new(uint256.Int).Div(
				new(uint256.Int).Mul(want, uint256.NewInt(13)), uint256.NewInt(10)), 1) {
				res, err := sim.CalcAmtIn(pool.CalcAmtInParams{
					TokenAmountOut: pool.TokenAmt{Token: tokenOut, Amount: *want}, TokenIn: tokenIn})
				require.NoError(t, err, name)
				require.Nil(t, res.RemainingTokenAmountOut, name)
				got := out(&res.TokenAmountIn.Amount)
				require.False(t, got.Lt(want), "%s: %s pays %s", name, want, got)
				if less := new(uint256.Int).SubUint64(&res.TokenAmountIn.Amount, 1); !less.IsZero() {
					got = out(less)
					require.True(t, got == nil || got.Lt(want), "%s: a smaller input covers %s", name, want)
				}
			}
		}
	}
}

// Route finding refuses a price that would be expired when a swap lands; indexing never refuses one.
func TestPoolSimulator_StaleCheck(t *testing.T) {
	t.Parallel()
	p := track(t, deployed())
	synctest.Test(t, func(t *testing.T) {
		var extra Extra
		require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
		extra.WrittenAt = time.Now().Unix()
		raw, err := json.Marshal(&extra)
		require.NoError(t, err)
		p.Extra, p.Timestamp = string(raw), extra.WrittenAt

		route, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
		require.NoError(t, err)
		index, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		params := pool.CalcAmtOutParams{TokenAmountIn: amt(testTSLA, "50000000000000000"), TokenOut: testUSDG}

		// The deployed price at an age of 2 seconds, on chain at block 144723283.
		res, err := route.CalcAmtOut(params)
		require.NoError(t, err)
		require.Equal(t, "19427436", res.TokenAmountOut.Amount.Dec())

		time.Sleep(time.Duration(extra.TTL)*time.Second - landingDelay)
		_, err = route.CalcAmtOut(params)
		require.NoError(t, err)
		time.Sleep(time.Second)
		_, err = route.CalcAmtOut(params)
		require.ErrorIs(t, err, ErrPriceExpired)
		_, err = route.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: amt(testUSDG, "1000000"), TokenIn: testTSLA})
		require.ErrorIs(t, err, ErrPriceExpired)
		time.Sleep(time.Hour)
		_, err = index.CalcAmtOut(params)
		require.NoError(t, err)
	})
}

// A route through several pairs of one vault cannot spend its stock twice.
func TestPoolSimulator_SharedVault(t *testing.T) {
	t.Parallel()
	sim, other := simulate(t, deployed()), simulate(t, deployed())
	limits := map[string]*uint256.Int{}
	pool.MergeSwapLimits(limits, sim)
	require.Equal(t, map[string]*uint256.Int{
		testVault + ":" + testTSLA: uint256.NewInt(40954505652431472), testVault + ":" + testUSDG: uint256.NewInt(85551853)}, limits)
	limit := swaplimit.NewInventory(DexType, limits)

	params := pool.CalcAmtOutParams{TokenAmountIn: amt(testUSDG, "12000000"), TokenOut: testTSLA, Limit: limit}
	res, err := sim.CalcAmtOut(params)
	require.NoError(t, err)
	sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: params.TokenAmountIn, TokenAmountOut: *res.TokenAmountOut,
		SwapInfo: res.SwapInfo, SwapLimit: limit})
	require.Equal(t, "97551853", limit.GetLimit(testVault+":"+testUSDG).Dec())
	_, err = other.CalcAmtOut(params)
	require.ErrorIs(t, err, ErrAbovePayoutRoom)
}

func TestPoolSimulator_CloneState(t *testing.T) {
	t.Parallel()
	swap := func(token, out, amount string) testutil.CloneOpU256 {
		return func(t testing.TB, sim pool.IPoolSim) {
			in := amt(token, amount)
			res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: out})
			require.NoError(t, err)
			sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
		}
	}
	testutil.TestCloneIsolationU256(t, simulate(t, deepBook()), map[string]testutil.CloneOpU256{
		"sell": swap(testTSLA, testUSDG, "30000000000000000"),
		"buy":  swap(testUSDG, testTSLA, "15000000"),
	})
}

// Every reason a swap reverts for is a refusal, and a pool that was never tracked quotes nothing.
func TestPoolSimulator_Refusals(t *testing.T) {
	t.Parallel()
	router := common.HexToAddress(testExecutor)
	for name, tc := range map[string]struct {
		change func(c *chain)
		err    error
	}{
		"executor is not a caller":       {func(c *chain) { c.caller.Allowed = false }, ErrCallerNotAllowed},
		"executor is the current router": {func(c *chain) { c.caller.Allowed, c.feature.Current = false, router }, nil},
		"executor is the next router":    {func(c *chain) { c.caller.Allowed, c.feature.Next = false, router }, nil},
		"executor is the past router":    {func(c *chain) { c.caller.Allowed, c.feature.Previous = false, router }, ErrCallerNotAllowed},
		"registry is paused":             {func(c *chain) { c.feature.Paused = true }, ErrCallerNotAllowed},
		"registry cannot be read":        {func(c *chain) { c.failing = "getFeature" }, ErrCallerNotAllowed},
		"pair is not live":               {func(c *chain) { c.price.Live = false }, ErrPairNotLive},
		"price is retracted":             {func(c *chain) { c.price.Bids = levels() }, ErrAboveTakeable},
		"writer saw more than was taken": {func(c *chain) { c.price.SeenBid = new(big.Int).Add(c.taken.Bid, big.NewInt(1)) }, ErrAboveTakeable},
		"level moved all the way":        {func(c *chain) { c.price.Widen = 50_000 }, ErrAboveTakeable},
		"nothing may be paid out":        {func(c *chain) { c.room[testUSDG] = "0" }, ErrAbovePayoutRoom},
	} {
		c := deployed()
		tc.change(c)
		_, err := simulate(t, c).CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: amt(testTSLA, "10000000000000000"), TokenOut: testUSDG})
		if tc.err == nil {
			require.NoError(t, err, name)
		} else {
			require.ErrorIs(t, err, tc.err, name)
		}
	}

	untracked, err := NewPoolSimulator(pool.FactoryParams{EntityPool: listedPool()})
	require.NoError(t, err)
	_, err = untracked.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: amt(testTSLA, "10000000000000000"), TokenOut: testUSDG})
	require.Error(t, err)
	_, err = simulate(t, deployed()).CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: amt(testTSLA, "1000"), TokenOut: testTSLA})
	require.ErrorIs(t, err, ErrInvalidToken)
}
