package unipool

import (
	"fmt"
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Liquidations replayed before pricing: State.updateState then Liquidate.liquidateUntilStable at the start of
// UniPoolPairSwap.swap, priced by the Kyber executor on pair.getReservesAndFees (one liquidation pass).
//
// Expected values come from the deployed pairs: the real Kyber tx, and pair.swap run on forge forks pinned at the
// fixture's block (the executor's amount through the executor module, the pair's state after the swap).

const (
	arbVault        = "0xabD8DC06559634e59F6698c33A5E65e90e917b91"
	bscUSDTBTCBPair = "0xce3b00f6badbceb506d97b6b32e0ac68c2cafd6b"

	// Fixtures of deployed pairs, written by TestTrackerLive_RecordFixtures.
	kyberTxFixture        = "testdata/arbitrum_ev_usdt0_527135457.json"
	bscWithdrawAllFixture = "testdata/bsc_usdt_btcb_134719108.json"
	// Arbitrum WETH/USD₮0 on a fork of block 528976684 after real borrows and 51 days of interest (vm.warp):
	// a swap there liquidates a tick of each side, then a second pass liquidates another tick of the USD₮0 loans.
	// Pair and vault state read with their getters on the fork. Not in that read, Aave's normalized income at
	// the swap time is stored as the index updated then, the vault's aToken balance as its recorded balance (the
	// vault keeps both equal), and Aave's liquidity as the reserve's at block 528976684.
	cascadeFixture = "testdata/arbitrum_weth_usdt0_fork_cascade.json"

	arbTsBlock527135458 = 1795528235 // Kyber tx 0xefa8c0df…
	bscTsBlock134719109 = 1795188452
	cascadeSwapTs       = 1800548069

	bscUSDTAddr  = "0x55d398326f99059ff775485246999027b3197955"
	bscBTCBAddr  = "0x7130d2a12b9bcbfae4f2634d864a1ee1ce3ead9c"
	liquidateGas = defaultGas + liquidationFirstTickGas
)

func loadFixture(t *testing.T, path string) *PoolSimulator {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var p entity.Pool
	require.NoError(t, json.Unmarshal(raw, &p))
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	return sim
}

// checkQuotes quotes each amountIn: want is the executor's amount, or the error the pair reverts with.
func checkQuotes(t *testing.T, sim *PoolSimulator, tokenIn, tokenOut string, cases map[string]any) {
	t.Helper()
	for amountIn, want := range cases {
		out, err := quoteOut(sim, tokenIn, tokenOut, bignumber.NewBig10(amountIn))
		if wantErr, ok := want.(error); ok {
			assert.ErrorIs(t, err, wantErr, "amountIn %s", amountIn)
			continue
		}
		if assert.NoError(t, err, "amountIn %s", amountIn) {
			assert.Equal(t, want, out.String(), "amountIn %s", amountIn)
		}
	}
}

// pairState is (reserve0, reserve1, vr0In, vr0Out, vr1In, vr1Out, totalBorrowed0, totalBorrowed1, totalLoans0,
// totalLoans1, lowestTick0, lowestTick1), as the pair stores them.
func lendingStorage(sim *PoolSimulator) string {
	return fmt.Sprintf("%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%d,%d", sim.reserve0.Dec(), sim.reserve1.Dec(),
		sim.vr0In.Dec(), sim.vr0Out.Dec(), sim.vr1In.Dec(), sim.vr1Out.Dec(), sim.totalBorrowed0.Dec(),
		sim.totalBorrowed1.Dec(), sim.side[0].TotalLoans.Dec(), sim.side[1].TotalLoans.Dec(),
		sim.side[0].LowestTick, sim.side[1].LowestTick)
}

// TestLiquidation_KyberTx: Kyber tx 0xefa8c0df… swapped 342465.75 EV for USD₮0 on arbitrum EV/USD₮0 in block
// 527135458. Its pair.swap liquidated USD₮0 tick 3677 first, and the user received 44127184; a quote on the
// stored reserves, without the liquidation, gives 44408004.
func TestLiquidation_KyberTx(t *testing.T) {
	pinNow(t, arbTsBlock527135458)
	sim := loadFixture(t, kyberTxFixture)
	ev, usdt0 := arbEVAddr, arbUSDTAddr

	res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: ev, Amount: bignumber.NewBig10("342465750000000000000000")},
		TokenOut:      usdt0,
	})
	require.NoError(t, err)
	assert.Equal(t, "44127184", res.TokenAmountOut.Amount.String())
	assert.Equal(t, int64(liquidateGas), res.Gas)

	// updateState at the swap: the pair's previewInterestMultiplier0/1 and previewYieldAccumulator
	var exec pairState
	preview, err := sim.liquidations(&exec, arbTsBlock527135458)
	require.NoError(t, err)
	assert.Equal(t, "1001342268626324191792468566", preview.multiplier[0].Dec())
	assert.Equal(t, "1072414442210703676113340848", preview.multiplier[1].Dec())
	assert.Equal(t, "1016076250719110212276399015", preview.yieldAcc[0].Dec())
	assert.Equal(t, rayU.Dec(), preview.yieldAcc[1].Dec())
	// getReservesAndFees at the swap, and the one tick the swap liquidated
	assert.Equal(t, [6]string{"4545222688761892286570348906", "597677034316", "4578793709830901363534211219",
		"4433952782530355292562815447", "611920782821", "592992765044"},
		[6]string{preview.reserve[0].Dec(), preview.reserve[1].Dec(), preview.vr[vr0In].Dec(),
			preview.vr[vr0Out].Dec(), preview.vr[vr1In].Dec(), preview.vr[vr1Out].Dec()})
	assert.Equal(t, 1, exec.liquidatedTicks)
	assert.Equal(t, int16(3677), sim.side[1].Ticks[0].Tick)
	assert.Equal(t, int16(3680), exec.side[1].Ticks[0].Tick)

	t.Run("EV -> USD₮0", func(t *testing.T) {
		checkQuotes(t, sim, ev, usdt0, map[string]any{
			"1000":                        ErrInsufficientOutputAmount,
			"7760301633890000":            ErrInsufficientOutputAmount,
			"7760301633890001":            "1",
			"109172313092960399231629":    "14067716",
			"10917231309296039923162940":  "1403475442",
			"109172313092960399231629400": "13742036691",
			"109172313092960399231629401": ErrExcessiveSpread,
		})
	})
	t.Run("USD₮0 -> EV", func(t *testing.T) {
		checkQuotes(t, sim, usdt0, ev, map[string]any{
			"1":           "7209729008176326",
			"25094076":    "180914105713793069867826",
			"2509407648":  "18018626526442516281986805",
			"25094076482": "173828646570503963564036505",
			"25094076483": ErrExcessiveSpread,
		})
	})
	t.Run("exact out", func(t *testing.T) {
		for _, tc := range []struct{ tokenIn, tokenOut, amountOut, wantIn string }{
			{ev, usdt0, "1", "7760301633890001"},
			{ev, usdt0, "13742036", "106644815814452940582663"},
			{ev, usdt0, "137420366", "1066670681461948235022824"},
			{usdt0, ev, "173828646570503963564", "24111"},
			{usdt0, ev, "173828646570503963564036", "24111234"},
		} {
			in, err := quoteIn(sim, tc.tokenIn, tc.tokenOut, bignumber.NewBig10(tc.amountOut))
			require.NoError(t, err, tc.amountOut)
			assert.Equal(t, tc.wantIn, in.String(), tc.amountOut)
		}
	})
	t.Run("testutil", func(t *testing.T) {
		testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: sim})
	})
}

// TestLiquidation_SplitRoute: two chunks through the pair in block 527135458. The first liquidates tick 3677
// and stores what pair.swap stores; the second runs on that state, with nothing left to liquidate.
func TestLiquidation_SplitRoute(t *testing.T) {
	pinNow(t, arbTsBlock527135458)
	base := loadFixture(t, kyberTxFixture)
	ev, usdt0 := arbEVAddr, arbUSDTAddr
	tick3677 := base.side[1].Ticks[0]

	for _, tc := range []struct {
		name                string
		tokenIn1, tokenOut1 string
		amountIn1, wantOut1 string
		wantStorage         string // pair storage after the first swap
		tokenIn2, tokenOut2 string
		amountIn2           string
		wantOut2            any
	}{
		{
			name:     "USD₮0, then USD₮0",
			tokenIn1: usdt0, tokenOut1: ev, amountIn1: "12923449388", wantOut1: "91256905933792414341553213",
			wantStorage: "4453965782828099872228795693,610587560255,4578793709830901363534211219," +
				"4342695876596562878221262234,624831308760,592992765044,3420116181327631354856698,304422695053,8,461,-3604,3680",
			tokenIn2: usdt0, tokenOut2: ev, amountIn2: "2509407648", wantOut2: "17284583737622634986142916",
		},
		{
			name:     "USD₮0 up to the spread limit, then USD₮0",
			tokenIn1: usdt0, tokenOut1: ev, amountIn1: "25094076482", wantOut1: "173828646570503963564036505",
			wantStorage: "4371394042191388323006312401,622746016722,4578793709830901363534211219," +
				"4260124135959851328998778942,636989765227,592992765044,3420116181327631354856698,304422695053,8,461,-3604,3680",
			tokenIn2: usdt0, tokenOut2: ev, amountIn2: "2509407648", wantOut2: ErrExcessiveSpread,
		},
		{
			name:     "EV, then EV",
			tokenIn1: ev, tokenOut1: usdt0, amountIn1: "56223741242874605604289141", wantOut1: "7157596040",
			wantStorage: "4601390206263524017569033758,590519438276,4634961227332533094532896071," +
				"4433952782530355292562815447,611920782821,585835169004,3420116181327631354856698,304422695053,8,461,-3604,3680",
			tokenIn2: ev, tokenOut2: usdt0, amountIn2: "10917231309296039923162940", wantOut2: "1369772021",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sim := base.CloneState().(*PoolSimulator)
			require.Equal(t, tc.wantOut1, swapChunk(t, sim, tc.tokenIn1, tc.tokenOut1, bignumber.NewBig10(tc.amountIn1)))
			assert.Equal(t, tc.wantStorage, lendingStorage(sim))
			assert.Equal(t, uint64(arbTsBlock527135458), sim.lastUpdateTimestamp)
			// tick 3677 is gone, and the vault paid its EV: idle, one share per EV unit
			assert.Equal(t, int16(3680), sim.side[1].Ticks[0].Tick)
			assert.Len(t, sim.side[1].Ticks, len(base.side[1].Ticks)-1)
			var paid uint256.Int
			paid.Sub(&base.vault[0].TotalShares, &sim.vault[0].TotalShares)
			assert.Equal(t, tick3677.Shares.Dec(), paid.Dec())
			assert.Equal(t, "15561228089822157204040530", paid.Sub(&base.vault[0].TotalBalance, &sim.vault[0].TotalBalance).Dec())

			res, err := sim.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn2, Amount: bignumber.NewBig10(tc.amountIn2)},
				TokenOut:      tc.tokenOut2,
			})
			if wantErr, ok := tc.wantOut2.(error); ok {
				assert.ErrorIs(t, err, wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantOut2, res.TokenAmountOut.Amount.String())
			assert.Equal(t, int64(defaultGas), res.Gas)
		})
	}
	// the chunks went to clones
	assert.Equal(t, tick3677, base.side[1].Ticks[0])
	assert.Equal(t, uint64(0), base.routeTime)
}

// TestLiquidation_WithdrawAllFromAave: BSC USDT/BTCB in block 134719109. The pending USDT loan at tick -1086 holds
// every vault share of BTCB, which the vault keeps on Aave: Aave pays the vault's whole aToken balance.
func TestLiquidation_WithdrawAllFromAave(t *testing.T) {
	pinNow(t, bscTsBlock134719109)
	sim := loadFixture(t, bscWithdrawAllFixture)
	usdt, btcb := bscUSDTAddr, bscBTCBAddr
	require.True(t, sim.side[0].Ticks[0].Shares.Eq(&sim.vault[1].TotalShares))

	preview, err := sim.liquidations(new(pairState), bscTsBlock134719109)
	require.NoError(t, err)
	assert.Equal(t, "1088308550193639120730811757", preview.multiplier[0].Dec())
	assert.Equal(t, "1000070044269344632319561050", preview.multiplier[1].Dec())
	// projected from Aave's stored index and rate
	assert.Equal(t, "1000114771671070411542480292", preview.yieldAcc[0].Dec())
	assert.Equal(t, "1015778126605452782619400376", preview.yieldAcc[1].Dec())

	checkQuotes(t, sim, usdt, btcb, map[string]any{
		"53462":               ErrInsufficientOutputAmount,
		"53463":               "1",
		"1303998402218614643": "24363805159509", // the swap of the block
		"1642515884203354584": "30679774866271",
		"1642515884203354585": ErrExcessiveSpread,
	})
	checkQuotes(t, sim, btcb, usdt, map[string]any{"1": ErrExcessiveSpread, "1000": ErrExcessiveSpread})

	in, err := quoteIn(sim, usdt, btcb, big.NewInt(30679774866))
	require.NoError(t, err)
	assert.Equal(t, "1640216078929111", in.String())

	sim2 := sim.CloneState().(*PoolSimulator)
	require.Equal(t, "15810831664706", swapChunk(t, sim2, usdt, btcb, bignumber.NewBig10("845895680364727610")))
	assert.Equal(t, "1008328897593809376547,24861054939555892,1170527973258254878854,935355407808300972125,"+
		"25332842590749511,21873736497708728,0,24479539913,0,1,32767,1469", lendingStorage(sim2))
	assert.Empty(t, sim2.side[0].Ticks)
	assert.True(t, sim2.vault[1].TotalShares.IsZero())
	assert.True(t, sim2.vault[1].ScaledBalance.IsZero())
	out, err := quoteOut(sim2, usdt, btcb, bignumber.NewBig10("164251588420335458"))
	require.NoError(t, err)
	assert.Equal(t, "3067415792257", out.String())
}

// TestLiquidation_Cascade: a swap on the fork state of cascadeFixture liquidates WETH tick -2027 and USD₮0 tick
// 2037 in a first pass, then USD₮0 tick 2039 in a second. The executor prices on the first pass only.
func TestLiquidation_Cascade(t *testing.T) {
	pinNow(t, cascadeSwapTs)
	sim := loadFixture(t, cascadeFixture)
	weth, usdt0 := arbWETHAddr, arbUSDTAddr

	var exec pairState
	preview, err := sim.liquidations(&exec, cascadeSwapTs)
	require.NoError(t, err)
	assert.Equal(t, [6]string{"1409990159557320277", "2337487056", "1437785619707973163", "1408216232217087712",
		"2334390925", "2290128830"}, [6]string{preview.reserve[0].Dec(), preview.reserve[1].Dec(),
		preview.vr[vr0In].Dec(), preview.vr[vr0Out].Dec(), preview.vr[vr1In].Dec(), preview.vr[vr1Out].Dec()})
	assert.Equal(t, 3, exec.liquidatedTicks)
	assert.Equal(t, [2]int16{-2015, 2049}, [2]int16{exec.side[0].LowestTick, exec.side[1].LowestTick})

	t.Run("USD₮0 -> WETH: the executor pays the first pass's amount, below what the pair accepts", func(t *testing.T) {
		checkQuotes(t, sim, usdt0, weth, map[string]any{
			"1":        "602147558",
			"65593":    "39495557069470",
			"6559357":  "3938653846665520",
			"65593575": "38419439996658324",
		})
	})
	t.Run("WETH -> USD₮0: the executor's amount breaks K but for dust", func(t *testing.T) {
		checkQuotes(t, sim, weth, usdt0, map[string]any{
			"634706647":         ErrInvalidK,
			"634706648":         "1",
			"62798485984463":    ErrInvalidK,
			"6279848598446396":  ErrInvalidK,
			"62798485984463964": ErrExcessiveSpread,
		})
	})
	t.Run("exact out", func(t *testing.T) {
		for _, tc := range []struct {
			tokenIn, tokenOut, amountOut string
			wantIn                       any
		}{
			// the least input of the pair is 63804, where the executor pays only 38418374688010
			{usdt0, weth, "38469004168727", "63889"},
			{weth, usdt0, "1", "634706648"},
			{weth, usdt0, "10", "6347066502"},
			{weth, usdt0, "94", "59662427310"},
			{weth, usdt0, "1000", ErrInvalidK},
			{weth, usdt0, "94823", ErrInvalidK},
		} {
			in, err := quoteIn(sim, tc.tokenIn, tc.tokenOut, bignumber.NewBig10(tc.amountOut))
			if wantErr, ok := tc.wantIn.(error); ok {
				assert.ErrorIs(t, err, wantErr, tc.amountOut)
				continue
			}
			require.NoError(t, err, tc.amountOut)
			assert.Equal(t, tc.wantIn, in.String(), tc.amountOut)
			// the least input whose quote covers amountOut
			out, err := quoteOut(sim, tc.tokenIn, tc.tokenOut, in)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, out.Cmp(bignumber.NewBig10(tc.amountOut)), 0)
			less, err := quoteOut(sim, tc.tokenIn, tc.tokenOut, new(big.Int).Sub(in, bignumber.One))
			assert.True(t, err != nil || less.Cmp(bignumber.NewBig10(tc.amountOut)) < 0)
		}
	})
	t.Run("split route", func(t *testing.T) {
		for _, tc := range []struct {
			amountIn2 string
			wantOut2  any
		}{{"6559357", "3832409673322575"}, {"33780691", ErrExcessiveSpread}} {
			sim2 := sim.CloneState().(*PoolSimulator)
			require.Equal(t, "20051329453219703", swapChunk(t, sim2, usdt0, weth, big.NewInt(33780691)))
			assert.Equal(t, "1397581222238080116,2359592415,1445578668074959597,1388164902763868009,2368168238,"+
				"2278693354,1078903913366629426,1785887523,307,304,-2015,2049", lendingStorage(sim2))
			out, err := quoteOut(sim2, usdt0, weth, bignumber.NewBig10(tc.amountIn2))
			if wantErr, ok := tc.wantOut2.(error); ok {
				assert.ErrorIs(t, err, wantErr)
				continue
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantOut2, out.String())
		}
	})
}

// A clone's liquidating swap leaves the original as it was: CloneState copies the vault records, and the tick
// lists it shares are re-sliced, never written in place.
func TestLiquidation_CloneStateIsolation(t *testing.T) {
	pinNow(t, arbTsBlock527135458)
	sim := loadFixture(t, kyberTxFixture)
	before := *sim
	beforeTicks := [2][]loanTick{append([]loanTick(nil), sim.side[0].Ticks...), append([]loanTick(nil), sim.side[1].Ticks...)}
	swap := func(tokenIn, tokenOut, amount string) testutil.CloneOp {
		return testutil.SwapOp(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: bignumber.NewBig10(amount)}, TokenOut: tokenOut})
	}
	testutil.TestCloneIsolation(t, testutil.LegacySim{IPoolSim: sim}, map[string]testutil.CloneOp{
		"EV in":    swap(arbEVAddr, arbUSDTAddr, "342465750000000000000000"),
		"USD₮0 in": swap(arbUSDTAddr, arbEVAddr, "12923449388"),
	})
	assert.Equal(t, beforeTicks, [2][]loanTick{sim.side[0].Ticks, sim.side[1].Ticks})
	assert.Equal(t, before.vault, sim.vault)
	assert.Equal(t, before.side[1].TotalLoans, sim.side[1].TotalLoans)
	assert.Equal(t, uint64(0), sim.routeTime)
	out, err := quoteOut(sim, arbEVAddr, arbUSDTAddr, bignumber.NewBig10("342465750000000000000000"))
	require.NoError(t, err)
	assert.Equal(t, "44127184", out.String())
}

// The swap a router builds runs in one block: once UpdateBalance applied a swap, the next quotes keep its time.
func TestLiquidation_RouteKeepsTheBlockTime(t *testing.T) {
	pinNow(t, arbTsBlock527135458)
	sim := loadFixture(t, kyberTxFixture)
	swapChunk(t, sim, arbUSDTAddr, arbEVAddr, big.NewInt(12923449388))
	want, err := quoteOut(sim, arbUSDTAddr, arbEVAddr, big.NewInt(2509407648))
	require.NoError(t, err)
	pinNow(t, arbTsBlock527135458+60)
	got, err := quoteOut(sim, arbUSDTAddr, arbEVAddr, big.NewInt(2509407648))
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// pending compares the lowest tick's price, stored with it, with the trigger price instead of converting the
// price to a tick: on every fixture, at times around its liquidation, before and after the liquidations, it
// agrees with the tick comparison of processLiquidation.
func TestLiquidation_PendingMatchesCurrentTick(t *testing.T) {
	t.Parallel()
	var seen [2]int
	check := func(st *pairState, msgAndArgs ...any) {
		want := false
		for s := range 2 {
			side := &st.side[s]
			if int(side.LowestTick) >= minTick && int(side.LowestTick) <= maxTick {
				var price uint256.Int
				require.NoError(t, calcPriceAtTick(&price, int(side.LowestTick)))
				require.Equal(t, price.Dec(), side.LowestPrice.Dec(), msgAndArgs...)
			}
			if side.TotalLoans.IsZero() {
				continue
			}
			current, err := st.currentTick(s, &st.reserve)
			require.NoError(t, err)
			want = want || int(side.LowestTick) <= current
		}
		got, err := st.pending()
		require.NoError(t, err)
		require.Equal(t, want, got, msgAndArgs...)
		seen[boolIndex(got)]++
	}
	for _, f := range []struct {
		path string
		ts   uint64
	}{{kyberTxFixture, arbTsBlock527135458}, {bscWithdrawAllFixture, bscTsBlock134719109}, {cascadeFixture, cascadeSwapTs}} {
		sim := loadFixture(t, f.path)
		for dt := uint64(0); dt < 4*86400; dt += 97 {
			now := f.ts - 2*86400 + dt
			if now < sim.lastUpdateTimestamp {
				continue
			}
			var st, exec pairState
			require.NoError(t, sim.updatedState(&st, now))
			check(&st, "%s at %d", f.path, now)
			// the lowest ticks the liquidations leave
			_, err := sim.liquidations(&exec, now)
			require.NoError(t, err)
			check(&exec, "%s at %d, liquidated", f.path, now)
		}
	}
	// EV/USD₮0 is not pending until the price reaches tick 3677
	assert.Positive(t, seen[0])
	assert.Positive(t, seen[1])
}

func boolIndex(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestTickMath(t *testing.T) {
	t.Parallel()
	// values of the deployed pair.calcPriceAtTick(t, RAY, RAY, false)
	for tick, want := range map[int]string{
		minTick: "100",
		0:       "999999999999999999851248658",
		1:       "1010000000000000000001853596",
		maxTick: maxPriceU.Dec(),
	} {
		var p uint256.Int
		require.NoError(t, calcPriceAtTick(&p, tick))
		assert.Equal(t, want, p.Dec(), "tick %d", tick)
	}
	assert.ErrorIs(t, calcPriceAtTick(new(uint256.Int), maxTick+1), ErrTickMathInvalidTick)
	assert.ErrorIs(t, calcPriceAtTick(new(uint256.Int), minTick-1), ErrTickMathInvalidTick)

	// calcTickAtPrice rounds down: every P(t) maps to t and P(t) - 1 to t - 1
	var p uint256.Int
	for tick := minTick; tick <= maxTick; tick++ {
		require.NoError(t, calcPriceAtTick(&p, tick))
		got, err := calcTickAtPriceDown(&p)
		require.NoError(t, err)
		require.Equal(t, tick, got)
		if tick > minTick {
			got, err = calcTickAtPriceDown(p.SubUint64(&p, 1))
			require.NoError(t, err)
			require.Equal(t, tick-1, got)
		}
	}
	assert.Equal(t, 0, tickOf(calcTickAtPriceDown(uint256.MustFromDecimal("1010000000000000000000000000"))))
	_, err := calcTickAtPriceDown(uint256.NewInt(99))
	assert.ErrorIs(t, err, ErrTickMathInvalidPrice)
	_, err = calcTickAtPriceDown(new(uint256.Int).AddUint64(maxPriceU, 1))
	assert.ErrorIs(t, err, ErrTickMathInvalidPrice)
}

func tickOf(tick int, _ error) int { return tick }
