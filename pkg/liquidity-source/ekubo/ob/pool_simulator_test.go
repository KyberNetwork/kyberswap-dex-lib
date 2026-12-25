package ekuboob_test

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	ekuboob "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/ob"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	testCore        = "0x00000000000014aa86c5d3c41765bb24e11bd701"
	testLimitOrders = "0x4595274bb18aaa81fefcf9e4dbcb018dd0d4b05a"
	testDataFetcher = "0xbd22604f2714a24646a583aff3b2ffc88d15e6d6"
	testRouter      = "0xafd6ebc00c04c5162e86ab0a7ef3ca3e7cb08aa6"
	testZero        = "0x0000000000000000000000000000000000000000"
	testUSDC        = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	testWETH        = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"
	testTokenA      = "0x1000000000000000000000000000000000000001"
	testTokenB      = "0x2000000000000000000000000000000000000002"
)

func makeEntityPool(
	t *testing.T,
	rawToken0, rawToken1 string,
	extra ekuboob.Extra,
	blockNumber uint64,
	maxAgeSec int64,
	ts int64,
) entity.Pool {
	t.Helper()
	t0 := common.HexToAddress(rawToken0)
	t1 := common.HexToAddress(rawToken1)
	loAddr := common.HexToAddress(testLimitOrders)

	staticBytes, err := json.Marshal(ekuboob.StaticExtra{
		Core:        testCore,
		LimitOrders: testLimitOrders,
		DataFetcher: testDataFetcher,
		Router:      testRouter,
		Token0:      hexutil.Encode(t0[:]),
		Token1:      hexutil.Encode(t1[:]),
		MaxAgeSec:   maxAgeSec,
	})
	require.NoError(t, err)

	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)

	var askSum, bidSum uint256.Int
	for _, a := range extra.Asks {
		if a.Depth != nil {
			askSum.Add(&askSum, a.Depth)
		}
	}
	for _, b := range extra.Bids {
		if b.Depth != nil {
			bidSum.Add(&bidSum, b.Depth)
		}
	}

	return entity.Pool{
		Address:     ekuboob.BookPoolAddress(loAddr, t0, t1),
		Exchange:    ekuboob.DexType,
		Type:        ekuboob.DexType,
		Timestamp:   ts,
		BlockNumber: blockNumber,
		Reserves:    entity.PoolReserves{askSum.Dec(), bidSum.Dec()},
		Tokens: []*entity.PoolToken{
			{Address: valueobject.ZeroToWrappedLower(hexutil.Encode(t0[:]), valueobject.ChainIDEthereum), Decimals: 18, Swappable: true},
			{Address: valueobject.ZeroToWrappedLower(hexutil.Encode(t1[:]), valueobject.ChainIDEthereum), Decimals: 6, Swappable: true},
		},
		StaticExtra: string(staticBytes),
		Extra:       string(extraBytes),
	}
}

func TestPoolSimulator_MainnetETHUSDCExample(t *testing.T) {
	t.Parallel()

	ep := makeEntityPool(
		t,
		testZero,
		testUSDC,
		ekuboob.Extra{
			Tracked: true,
			Asks: []ekuboob.Level{
				{Level: -204_355, Depth: uint256.MustFromDecimal("1500000000000000")},
			},
		},
		26_674_532,
		0,
		time.Now().Unix(),
	)

	sim, err := pool.FactoryPoolSim(ekuboob.DexType)(pool.FactoryParams{
		EntityPool: ep,
		ChainID:    valueobject.ChainIDEthereum,
		Opts:       pool.FactoryOpts{StaleCheck: true},
	})
	require.NoError(t, err)
	require.Contains(t, pool.CanCalcAmountIn, ekuboob.DexType)

	// Only USDC -> WETH (ask side) has liquidity; WETH -> USDC (bid side) is empty and not advertised.
	require.Equal(t, []string{testWETH}, sim.CanSwapFrom(testUSDC))
	require.Empty(t, sim.CanSwapFrom(testWETH))
	require.Equal(t, []string{testUSDC}, sim.CanSwapTo(testWETH))
	require.Empty(t, sim.CanSwapTo(testUSDC))

	nativeSim, ok := sim.(pool.IPoolSupportNativeSwap)
	require.True(t, ok)
	require.True(t, nativeSim.SwapReturnNativeOut(testUSDC, testWETH, valueobject.ChainIDEthereum))
	require.False(t, nativeSim.SwapReceiveNativeIn(testUSDC, testWETH, valueobject.ChainIDEthereum))
	require.True(t, nativeSim.SwapReceiveNativeIn(testWETH, testUSDC, valueobject.ChainIDEthereum))
	require.False(t, nativeSim.SwapReturnNativeOut(testWETH, testUSDC, valueobject.ChainIDEthereum))

	meta := sim.GetMetaInfo(testUSDC, testWETH).(ekuboob.PoolMeta)
	require.Equal(t, uint64(26_674_532), meta.BlockNumber)
	require.Equal(t, common.HexToAddress(testCore), meta.Core)
	require.Equal(t, common.HexToAddress(testLimitOrders), meta.LimitOrders)
	require.Equal(t, common.Address{}, meta.Token0)
	require.Equal(t, common.HexToAddress(testUSDC), meta.Token1)
	require.True(t, meta.IsToken1)

	// Take 1,538,098 micro USDC -> 1,153,465,089,675,384 wei ETH, leaving 346,534,910,324,616 wei ETH.
	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testUSDC, Amount: *uint256.NewInt(1_538_098)},
		TokenOut:      testWETH,
	})
	require.NoError(t, err)
	require.Equal(t, "1153465089675384", res.TokenAmountOut.Amount.Dec())
	require.Nil(t, res.RemainingTokenAmountIn)

	info := res.SwapInfo.(ekuboob.SwapInfo)
	require.Equal(t, int32(-204_355), info.StartLevel)
	require.Equal(t, -204_355+ekuboob.LimitLevelBuffer, info.LimitLevel)

	// The encoder receives SwapInfo through JSON.
	decoded, err := util.AnyToStruct[ekuboob.SwapInfo](res.SwapInfo)
	require.NoError(t, err)
	require.Equal(t, "1538098", decoded.ConsumedAmount.Dec())
	require.Equal(t, info.LimitLevel, decoded.LimitLevel)
	require.False(t, info.AllowPartial)
	require.True(t, info.ConsumeAll)

	hop, err := ekuboob.EncodeYulRouterHop(info)
	require.NoError(t, err)
	require.Equal(t,
		"0x034595274bb18aaa81fefcf9e4dbcb018dd0d4b05a0000000000000000000000000000000000000000a0b86991c6218b36c1d19d4a2e9eb0ce3606eb48fce1bdfce22100",
		hexutil.Encode(hop[:]),
	)

	// Exact-out for 1,153,465,089,675,384 wei ETH requires 1,538,098 micro USDC.
	calcIn := sim.(pool.ICalcAmtIn)
	inRes, err := calcIn.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: testWETH, Amount: *uint256.NewInt(1_153_465_089_675_384)},
		TokenIn:        testUSDC,
	})
	require.NoError(t, err)
	require.Equal(t, "1538098", inRes.TokenAmountIn.Amount.Dec())
	require.Nil(t, inRes.RemainingTokenAmountOut)

	// UpdateState books the partial fill and leaves 346,534,910,324,616 wei ETH.
	sim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: testUSDC, Amount: *uint256.NewInt(1_538_098)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	reserves := sim.GetReserves()
	require.Equal(t, "346534910324616", reserves[0].Dec())
	require.Equal(t, "0", reserves[1].Dec())

	// Asking for 1,000,000 micro USDC against the remaining 346,534,910,324,616 wei ETH is more than
	// the book can take (exact cost ceil(346534910324616 * priceX128 / 2^128) = 462,090 micro USDC), so it is refused.
	pAsk, err := ekuboob.LevelToPriceX128(-204_355)
	require.NoError(t, err)
	remCost := ekuboob.MulPriceX128Up(uint256.NewInt(346_534_910_324_616), &pAsk)
	require.Equal(t, "462090", remCost.Dec())

	for _, over := range []*uint256.Int{uint256.NewInt(1_000_000), uint256.NewInt(462_091)} {
		_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: testUSDC, Amount: *over}, TokenOut: testWETH,
		})
		require.ErrorIs(t, err, ekuboob.ErrInsufficientDepth)
	}
	res2, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testUSDC, Amount: remCost},
		TokenOut:      testWETH,
	})
	require.NoError(t, err)
	require.Equal(t, "346534910324616", res2.TokenAmountOut.Amount.Dec())
	require.Nil(t, res2.RemainingTokenAmountIn)

	// Draining the remainder empties the book and disables CanSwapFrom(USDC).
	sim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: testUSDC, Amount: remCost},
		TokenAmountOut: *res2.TokenAmountOut,
		SwapInfo:       res2.SwapInfo,
	})
	require.Equal(t, "0", sim.GetReserves()[0].Dec())
	require.Empty(t, sim.CanSwapFrom(testUSDC))
	_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testUSDC, Amount: *uint256.NewInt(100)},
		TokenOut:      testWETH,
	})
	require.ErrorIs(t, err, ekuboob.ErrEmptyBook)
}

func multiLevelBookSim(t *testing.T) *ekuboob.PoolSimulator {
	t.Helper()
	ep := makeEntityPool(
		t,
		testTokenA,
		testTokenB,
		ekuboob.Extra{
			Tracked: true,
			Asks: []ekuboob.Level{
				{Level: -200, Depth: uint256.NewInt(1_000_000)},
				{Level: 0, Depth: uint256.NewInt(2_000_000)},
				{Level: 300, Depth: uint256.NewInt(3_000_000)},
			},
			Bids: []ekuboob.Level{
				{Level: 150, Depth: uint256.NewInt(1_500_000)},
				{Level: 0, Depth: uint256.NewInt(2_000_000)},
				{Level: -500, Depth: uint256.NewInt(4_000_000)},
			},
		},
		26_674_532,
		0,
		time.Now().Unix(),
	)
	sim, err := ekuboob.NewPoolSimulator(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	return sim
}

func TestPoolSimulator_MultiLevelAllFourModesAndRoundTrip(t *testing.T) {
	t.Parallel()

	sim := multiLevelBookSim(t)

	pNeg200, err := ekuboob.LevelToPriceX128(-200)
	require.NoError(t, err)
	p0, err := ekuboob.LevelToPriceX128(0)
	require.NoError(t, err)
	pNeg150, err := ekuboob.LevelToPriceX128(-150)
	require.NoError(t, err)

	// Exact-out 2,500,000 TokenA (fills 1,000,000 at ask -200 + 1,500,000 at ask 0).
	costAsk1 := ekuboob.MulPriceX128Up(uint256.NewInt(1_000_000), &pNeg200)
	costAsk2 := ekuboob.MulPriceX128Up(uint256.NewInt(1_500_000), &p0)
	var wantTokenBIn uint256.Int
	wantTokenBIn.Add(&costAsk1, &costAsk2)

	// Exact-out 3,000,000 TokenB (fills 1,500,000 at bid 150 [priceLevel=-150] + 1,500,000 at bid 0).
	costBid1 := ekuboob.MulPriceX128Up(uint256.NewInt(1_500_000), &pNeg150)
	costBid2 := ekuboob.MulPriceX128Up(uint256.NewInt(1_500_000), &p0)
	var wantTokenAIn uint256.Int
	wantTokenAIn.Add(&costBid1, &costBid2)

	testutil.TestCalcAmountInIPoolSim(t, sim, map[int]map[int]map[string]string{
		1: {0: {
			"0":       "",
			"2500000": wantTokenBIn.Dec(),
			"6000000": "6071563", // exhausts all 3 ask levels (980199 + 2000000 + 3091364)
		}},
		0: {1: {
			"0":       "",
			"3000000": wantTokenAIn.Dec(),
			"7500000": "7682753", // exhausts all 3 bid levels (1477668 + 2000000 + 4205085)
		}},
	})

	testutil.TestCalcAmtOutIPoolSim(t, sim, map[int]map[int]map[string]string{
		1: {0: {
			"0":                "",
			wantTokenBIn.Dec(): "2500000",
			"6071563":          "6000000",
			"6071564":          "6000000", // the contract keeps an input too small to buy 1 more unit
			"6071565":          "", // more than the whole side takes
			"50000000":         "",
		}},
		0: {1: {
			"0":                "",
			wantTokenAIn.Dec(): "3000000",
			"7682753":          "7500000",
			"7682754":          "7500000", // the contract keeps an input too small to buy 1 more unit
			"7682755":          "", // more than the whole side takes
			"50000000":         "",
		}},
	})

	// Round-trip minimality across a wide range of output amounts in both directions, plus partial fills.
	for _, dir := range [][2]string{{testTokenB, testTokenA}, {testTokenA, testTokenB}} {
		tokenIn, tokenOut := dir[0], dir[1]
		for _, wantStr := range []string{"1", "7", "999", "500000", "1000000", "1000001", "2500000", "4321987", "5999999"} {
			want := uint256.MustFromDecimal(wantStr)
			inRes, err := sim.CalcAmtIn(pool.CalcAmtInParams{
				TokenAmountOut: pool.TokenAmt{Token: tokenOut, Amount: *want},
				TokenIn:        tokenIn,
			})
			require.NoError(t, err, "%s -> %s want=%s", tokenIn, tokenOut, wantStr)
			require.Nil(t, inRes.RemainingTokenAmountOut)

			outRes, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
				TokenAmountIn: *inRes.TokenAmountIn,
				TokenOut:      tokenOut,
			})
			require.NoError(t, err)
			require.False(t, outRes.TokenAmountOut.Amount.Lt(want), "CalcAmtOut(%s)=%s < want=%s",
				inRes.TokenAmountIn.Amount.Dec(), outRes.TokenAmountOut.Amount.Dec(), wantStr)

			if inRes.TokenAmountIn.Amount.Gt(big256.U1) {
				var less uint256.Int
				less.SubUint64(&inRes.TokenAmountIn.Amount, 1)
				if fewerRes, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: tokenIn, Amount: less},
					TokenOut:      tokenOut,
				}); err == nil {
					require.True(t, fewerRes.TokenAmountOut.Amount.Lt(want),
						"input %s was not minimal: %s also yielded %s >= %s",
						inRes.TokenAmountIn.Amount.Dec(), less.Dec(), fewerRes.TokenAmountOut.Amount.Dec(), wantStr)
				}
			}
		}

		// Partial exact-out beyond total book depth returns RemainingTokenAmountOut = want - totalDepth.
		beyond := uint256.NewInt(10_000_000)
		partialIn, err := sim.CalcAmtIn(pool.CalcAmtInParams{
			TokenAmountOut: pool.TokenAmt{Token: tokenOut, Amount: *beyond},
			TokenIn:        tokenIn,
		})
		require.NoError(t, err)
		require.NotNil(t, partialIn.RemainingTokenAmountOut)
		checkOut, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: *partialIn.TokenAmountIn,
			TokenOut:      tokenOut,
		})
		require.NoError(t, err)
		var sumOut uint256.Int
		sumOut.Add(&checkOut.TokenAmountOut.Amount, &partialIn.RemainingTokenAmountOut.Amount)
		require.Equal(t, beyond.Dec(), sumOut.Dec())
	}
}

func TestPoolSimulator_HighPriceSubUnitRemainderAndErrors(t *testing.T) {
	t.Parallel()

	// High ask level (+69078 -> price ≈ 1000 TokenB per 1 unit of TokenA) so 1 unit of TokenA costs > 1000 TokenB.
	ep := makeEntityPool(
		t,
		testTokenA,
		testTokenB,
		ekuboob.Extra{
			Tracked: true,
			Asks: []ekuboob.Level{
				{Level: 69_078, Depth: uint256.NewInt(100)},
			},
		},
		26_674_532,
		0,
		time.Now().Unix(),
	)
	sim, err := ekuboob.NewPoolSimulator(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)

	pHigh, err := ekuboob.LevelToPriceX128(69_078)
	require.NoError(t, err)
	minOne := ekuboob.MinCostForOne(&pHigh)
	require.True(t, minOne.Gt(uint256.NewInt(1000)))

	// Input below minCostForOne fails with ErrAmountInTooSmall wrapping pool.ErrSwapAmountBelowMin.
	var belowMin uint256.Int
	belowMin.SubUint64(&minOne, 1)
	_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: belowMin},
		TokenOut:      testTokenA,
	})
	require.ErrorIs(t, err, ekuboob.ErrAmountInTooSmall)
	require.ErrorIs(t, err, pool.ErrSwapAmountBelowMin)

	// Zero amount and empty book do NOT wrap ErrSwapAmountBelowMin.
	assert.NotErrorIs(t, ekuboob.ErrZeroAmount, pool.ErrSwapAmountBelowMin)
	assert.NotErrorIs(t, ekuboob.ErrEmptyBook, pool.ErrSwapAmountBelowMin)

	// Input of minOne + 250 buys 1 unit of TokenA; under consumeAll=true ConsumedAmount is minOne + 250,
	// while NetCostAmount records the exact minOne cost for consumeAll=false callers.
	var withDust uint256.Int
	withDust.AddUint64(&minOne, 250)
	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: withDust},
		TokenOut:      testTokenA,
	})
	require.NoError(t, err)
	require.Equal(t, "1", res.TokenAmountOut.Amount.Dec())
	require.Nil(t, res.RemainingTokenAmountIn)
	info := res.SwapInfo.(ekuboob.SwapInfo)
	require.Equal(t, withDust.Dec(), info.ConsumedAmount.Dec())
	require.Equal(t, minOne.Dec(), info.NetCostAmount.Dec())

	// Overflow bounds: input > int128.max or calculated > int128.max at MaxLevel returns ErrAmountOverflow.
	_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *big256.U2Pow127},
		TokenOut:      testTokenA,
	})
	require.ErrorIs(t, err, ekuboob.ErrAmountOverflow)

	extremePool := makeEntityPool(
		t,
		testTokenA,
		testTokenB,
		ekuboob.Extra{
			Tracked: true,
			Asks: []ekuboob.Level{
				{Level: ekuboob.MaxLevel, Depth: big256.UMaxU112.Clone()},
			},
		},
		26_674_532,
		0,
		time.Now().Unix(),
	)
	extremeSim, err := ekuboob.NewPoolSimulator(pool.FactoryParams{EntityPool: extremePool})
	require.NoError(t, err)
	_, err = extremeSim.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: testTokenA, Amount: *big256.UMaxU112},
		TokenIn:        testTokenB,
	})
	require.ErrorIs(t, err, ekuboob.ErrAmountOverflow)
}

func TestPoolSimulator_UntrackedStaleAndSwapLimit(t *testing.T) {
	t.Parallel()

	// Untracked pool refuses quotes and advertises no directions.
	untrackedEP := makeEntityPool(t, testTokenA, testTokenB, ekuboob.Extra{Tracked: false}, 0, 0, time.Now().Unix())
	untrackedSim, err := ekuboob.NewPoolSimulator(pool.FactoryParams{EntityPool: untrackedEP})
	require.NoError(t, err)
	require.Empty(t, untrackedSim.CanSwapFrom(testTokenA))
	require.Empty(t, untrackedSim.CanSwapFrom(testTokenB))
	_, err = untrackedSim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(1000)},
		TokenOut:      testTokenA,
	})
	require.ErrorIs(t, err, ekuboob.ErrUntrackedState)

	// StaleCheck: when MaxAgeSec > 0, expired Timestamp fails under StaleCheck=true and succeeds under StaleCheck=false.
	oldTS := time.Now().Add(-10 * time.Minute).Unix()
	staleEP := makeEntityPool(
		t,
		testTokenA,
		testTokenB,
		ekuboob.Extra{Tracked: true, Asks: []ekuboob.Level{{Level: 0, Depth: uint256.NewInt(1000)}}},
		26_674_532,
		60,
		oldTS,
	)
	_, err = ekuboob.NewPoolSimulator(pool.FactoryParams{
		EntityPool: staleEP,
		Opts:       pool.FactoryOpts{StaleCheck: true},
	})
	require.ErrorIs(t, err, ekuboob.ErrStaleState)

	indexedSim, err := ekuboob.NewPoolSimulator(pool.FactoryParams{
		EntityPool: staleEP,
		Opts:       pool.FactoryOpts{StaleCheck: false},
	})
	require.NoError(t, err)
	res, err := indexedSim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(500)},
		TokenOut:      testTokenA,
	})
	require.NoError(t, err)
	require.Equal(t, "500", res.TokenAmountOut.Amount.Dec())

	// Binding SwapLimit check.
	tightLimit := swaplimit.NewInventory(ekuboob.DexType, map[string]*uint256.Int{
		testTokenA: uint256.NewInt(400),
	})
	_, err = indexedSim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(500)},
		TokenOut:      testTokenA,
		Limit:         tightLimit,
	})
	require.ErrorIs(t, err, ekuboob.ErrSwapLimitExceeded)
}

func TestPoolSimulator_CloneIsolationAndMsgpackRoundTrip(t *testing.T) {
	t.Parallel()

	sim := multiLevelBookSim(t)
	firstSwap := pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(1_500_000)},
		TokenOut:      testTokenA,
	}
	testutil.TestCloneStateIPoolSim(t, sim, firstSwap)

	ops := map[string]testutil.CloneOpU256{
		"ask and bid fills": func(tb testing.TB, s pool.IPoolSim) {
			for _, step := range []pool.CalcAmtOutParams{
				{TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(500_000)}, TokenOut: testTokenA},
				{TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(1_200_000)}, TokenOut: testTokenA},
				{TokenAmountIn: pool.TokenAmt{Token: testTokenA, Amount: *uint256.NewInt(800_000)}, TokenOut: testTokenB},
			} {
				out, err := s.CalcAmtOut(step)
				require.NoError(tb, err)
				s.UpdateState(pool.UpdateStateParams{
					TokenAmountIn:  step.TokenAmountIn,
					TokenAmountOut: *out.TokenAmountOut,
					SwapInfo:       out.SwapInfo,
				})
			}
		},
	}
	testutil.TestCloneIsolationU256(t, sim, ops)

	// Msgpack serialization round-trip after a partial level fill must preserve exact remaining book depth.
	mutated := sim.CloneState()
	r1, err := mutated.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(400_000)},
		TokenOut:      testTokenA,
	})
	require.NoError(t, err)
	mutated.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(400_000)},
		TokenAmountOut: *r1.TokenAmountOut,
		SwapInfo:       r1.SwapInfo,
	})

	encoded, err := msgpack.EncodePoolSimsMap(map[string]pool.IPoolSim{"book": mutated})
	require.NoError(t, err)
	decodedMap, err := msgpack.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	restored := decodedMap["book"]
	require.NotNil(t, restored)

	require.Equal(t, mutated.GetReserves(), restored.GetReserves())
	followUp := pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(2_000_000)},
		TokenOut:      testTokenA,
	}
	wantOut, err := mutated.CalcAmtOut(followUp)
	require.NoError(t, err)
	gotOut, err := restored.CalcAmtOut(followUp)
	require.NoError(t, err)
	require.Equal(t, wantOut.TokenAmountOut.Amount.Dec(), gotOut.TokenAmountOut.Amount.Dec())
	require.Equal(t, wantOut.Gas, gotOut.Gas)
}

// Verifies 0-wei parity against all 15 pinned Ethereum Sepolia block 12,319,690 YulRouter.quote(bytes)
// on-chain vectors (TUSD 0x5587AF6850b9c11d6694026db0984Fe8F4f44246 / TEST 0x6D8F0CD088f341d7361878fAdC870f0D3ee39D6b,
// including head + queued cohort summation on bid level 269379 and cross-word bitmap scan 269379 -> 269230).
func TestPoolSimulator_PinnedSepoliaBlock12319690OnchainParity(t *testing.T) {
	t.Parallel()

	const (
		sepoliaTUSD = "0x5587af6850b9c11d6694026db0984fe8f4f44246"
		sepoliaTEST = "0x6d8f0cd088f341d7361878fadc870f0d3ee39d6b"
	)

	bidHead := uint256.MustFromDecimal("199999370211514878222")
	bidQueued := uint256.MustFromDecimal("799998740423029756445")
	bid269379Depth := new(uint256.Int).Add(bidHead, bidQueued)

	ep := makeEntityPool(
		t,
		sepoliaTUSD,
		sepoliaTEST,
		ekuboob.Extra{
			Tracked: true,
			Asks: []ekuboob.Level{
				{Level: 269_429, Depth: uint256.MustFromDecimal("801000011")},
				{Level: 269_454, Depth: uint256.MustFromDecimal("250000000")},
				{Level: 269_479, Depth: uint256.MustFromDecimal("1500000000")},
			},
			Bids: []ekuboob.Level{
				{Level: 269_379, Depth: bid269379Depth},
				{Level: 269_329, Depth: uint256.MustFromDecimal("750000000000000000000")},
				{Level: 269_230, Depth: uint256.MustFromDecimal("500000000000000000000")},
			},
		},
		12_319_690,
		0,
		1_797_044_676,
	)

	sim, err := ekuboob.NewPoolSimulator(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)

	baseTakeGas := ekuboob.EstimateTakeGas(1, 0, 0)

	type sepoliaCase struct {
		name               string
		isExactOut         bool
		requestedAmount    string
		specifiedToken     string
		otherToken         string
		expectedStartLevel int32
		expectedLimitLevel int32
		expectedPartial    bool
		expectedConsumed   string
		expectedCalculated string
		expectedGasDelta   int64
	}

	cases := []sepoliaCase{
		{
			name:               "ask_exact_in_1l_partial",
			requestedAmount:    "200000000000000000000",
			specifiedToken:     sepoliaTEST,
			otherToken:         sepoliaTUSD,
			expectedStartLevel: 269_429,
			expectedLimitLevel: 269_529,
			expectedPartial:    false,
			expectedConsumed:   "200000000000000000000",
			expectedCalculated: "397999979",
			expectedGasDelta:   0,
		},
		{
			name:               "ask_exact_in_2l_sweep",
			requestedAmount:    "480000000000000000000",
			specifiedToken:     sepoliaTEST,
			otherToken:         sepoliaTUSD,
			expectedStartLevel: 269_429,
			expectedLimitLevel: 269_554,
			expectedPartial:    false,
			expectedConsumed:   "480000000000000000000",
			expectedCalculated: "954814932",
			expectedGasDelta:   ekuboob.ClearedBitmapWordGas + ekuboob.ExtraLevelGas,
		},
		{
			name:               "ask_exact_in_3l_sweep",
			requestedAmount:    "1150000000000000000000",
			specifiedToken:     sepoliaTEST,
			otherToken:         sepoliaTUSD,
			expectedStartLevel: 269_429,
			expectedLimitLevel: 269_579,
			expectedPartial:    false,
			expectedConsumed:   "1150000000000000000000",
			expectedCalculated: "2281705168",
			expectedGasDelta:   ekuboob.ClearedBitmapWordGas + 2*ekuboob.ExtraLevelGas,
		},
		{
			name:               "ask_exact_in_partial_fill",
			requestedAmount:    "5000000000000000000000",
			specifiedToken:     sepoliaTEST,
			otherToken:         sepoliaTUSD,
			expectedStartLevel: 269_429,
			expectedLimitLevel: 269_579,
			expectedPartial:    true,
			expectedConsumed:   "1286002362594789466156",
			expectedCalculated: "2551000011",
			expectedGasDelta:   ekuboob.ClearedBitmapWordGas + 2*ekuboob.ExtraLevelGas,
		},
		{
			name:               "ask_exact_out_1l_partial",
			isExactOut:         true,
			requestedAmount:    "250000000",
			specifiedToken:     sepoliaTUSD,
			otherToken:         sepoliaTEST,
			expectedStartLevel: 269_429,
			expectedLimitLevel: 269_529,
			expectedPartial:    false,
			expectedConsumed:   "250000000",
			expectedCalculated: "125628147156637575172",
			expectedGasDelta:   0,
		},
		{
			name:               "ask_exact_out_2l_sweep",
			isExactOut:         true,
			requestedAmount:    "1000000000",
			specifiedToken:     sepoliaTUSD,
			otherToken:         sepoliaTEST,
			expectedStartLevel: 269_429,
			expectedLimitLevel: 269_554,
			expectedPartial:    false,
			expectedConsumed:   "1000000000",
			expectedCalculated: "502762901260838392178",
			expectedGasDelta:   ekuboob.ClearedBitmapWordGas + ekuboob.ExtraLevelGas,
		},
		{
			name:               "ask_exact_out_3l_sweep",
			isExactOut:         true,
			requestedAmount:    "1800000000",
			specifiedToken:     sepoliaTUSD,
			otherToken:         sepoliaTEST,
			expectedStartLevel: 269_429,
			expectedLimitLevel: 269_579,
			expectedPartial:    false,
			expectedConsumed:   "1800000000",
			expectedCalculated: "906723743949815969042",
			expectedGasDelta:   ekuboob.ClearedBitmapWordGas + 2*ekuboob.ExtraLevelGas,
		},
		{
			name:               "ask_exact_out_full_book_exhaustion",
			isExactOut:         true,
			requestedAmount:    "2551000011",
			specifiedToken:     sepoliaTUSD,
			otherToken:         sepoliaTEST,
			expectedStartLevel: 269_429,
			expectedLimitLevel: 269_579,
			expectedPartial:    false,
			expectedConsumed:   "2551000011",
			expectedCalculated: "1286002362594789466156",
			expectedGasDelta:   ekuboob.ClearedBitmapWordGas + 2*ekuboob.ExtraLevelGas,
		},
		{
			name:               "bid_exact_in_head_only",
			requestedAmount:    "50000000",
			specifiedToken:     sepoliaTUSD,
			otherToken:         sepoliaTEST,
			expectedStartLevel: 269_379,
			expectedLimitLevel: 269_279,
			expectedPartial:    false,
			expectedConsumed:   "50000000",
			expectedCalculated: "25000314894242560888",
			expectedGasDelta:   0,
		},
		{
			name:               "bid_exact_in_queued_promo",
			requestedAmount:    "600000000",
			specifiedToken:     sepoliaTUSD,
			otherToken:         sepoliaTEST,
			expectedStartLevel: 269_379,
			expectedLimitLevel: 269_279,
			expectedPartial:    false,
			expectedConsumed:   "600000000",
			expectedCalculated: "300003778730910730665",
			expectedGasDelta:   0,
		},
		{
			name:               "bid_exact_in_3l_sweep",
			requestedAmount:    "3800000000",
			specifiedToken:     sepoliaTUSD,
			otherToken:         sepoliaTEST,
			expectedStartLevel: 269_379,
			expectedLimitLevel: 269_130,
			expectedPartial:    false,
			expectedConsumed:   "3800000000",
			expectedCalculated: "1894101329653592832791",
			expectedGasDelta:   ekuboob.ClearedBitmapWordGas + 2*ekuboob.ExtraLevelGas + ekuboob.ExtraBitmapWordGas,
		},
		{
			name:               "bid_exact_in_partial_fill",
			requestedAmount:    "6000000000",
			specifiedToken:     sepoliaTUSD,
			otherToken:         sepoliaTEST,
			expectedStartLevel: 269_379,
			expectedLimitLevel: 269_130,
			expectedPartial:    true,
			expectedConsumed:   "4522469588",
			expectedCalculated: "2249998110634544634667",
			expectedGasDelta:   2*ekuboob.ClearedBitmapWordGas + 2*ekuboob.ExtraLevelGas + ekuboob.ExtraBitmapWordGas,
		},
		{
			name:               "bid_exact_out_queued_promo",
			isExactOut:         true,
			requestedAmount:    "600000000000000000000",
			specifiedToken:     sepoliaTEST,
			otherToken:         sepoliaTUSD,
			expectedStartLevel: 269_379,
			expectedLimitLevel: 269_279,
			expectedPartial:    false,
			expectedConsumed:   "600000000000000000000",
			expectedCalculated: "1199984886",
			expectedGasDelta:   0,
		},
		{
			name:               "bid_exact_out_3l_sweep",
			isExactOut:         true,
			requestedAmount:    "2000000000000000000000",
			specifiedToken:     sepoliaTEST,
			otherToken:         sepoliaTUSD,
			expectedStartLevel: 269_379,
			expectedLimitLevel: 269_130,
			expectedPartial:    false,
			expectedConsumed:   "2000000000000000000000",
			expectedCalculated: "4014974040",
			expectedGasDelta:   ekuboob.ClearedBitmapWordGas + 2*ekuboob.ExtraLevelGas + ekuboob.ExtraBitmapWordGas,
		},
		{
			name:               "bid_exact_out_full_book_exhaustion",
			isExactOut:         true,
			requestedAmount:    "2249998110634544634667",
			specifiedToken:     sepoliaTEST,
			otherToken:         sepoliaTUSD,
			expectedStartLevel: 269_379,
			expectedLimitLevel: 269_130,
			expectedPartial:    false,
			expectedConsumed:   "2249998110634544634667",
			expectedCalculated: "4522469588",
			expectedGasDelta:   2*ekuboob.ClearedBitmapWordGas + 2*ekuboob.ExtraLevelGas + ekuboob.ExtraBitmapWordGas,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reqAmt := uint256.MustFromDecimal(tc.requestedAmount)
			if tc.isExactOut {
				res, err := sim.CalcAmtIn(pool.CalcAmtInParams{
					TokenAmountOut: pool.TokenAmt{Token: tc.specifiedToken, Amount: *reqAmt},
					TokenIn:        tc.otherToken,
				})
				require.NoError(t, err)
				require.Equal(t, tc.expectedCalculated, res.TokenAmountIn.Amount.Dec())
				require.Nil(t, res.RemainingTokenAmountOut)
				require.Equal(t, baseTakeGas+tc.expectedGasDelta, res.Gas)

				info := res.SwapInfo.(ekuboob.SwapInfo)
				require.Equal(t, tc.expectedStartLevel, info.StartLevel)
				require.Equal(t, tc.expectedLimitLevel, info.LimitLevel)
				require.False(t, info.AllowPartial)
				require.True(t, info.ConsumeAll)
				hop, err := ekuboob.EncodeYulRouterHop(info)
				require.NoError(t, err)
				require.Equal(t, ekuboob.YulRouterHopTypeLimitOrders, hop[0])
			} else {
				if tc.expectedPartial {
					// The chain takes only a part. That part alone must quote what the chain paid for it.
					_, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
						TokenAmountIn: pool.TokenAmt{Token: tc.specifiedToken, Amount: *reqAmt},
						TokenOut:      tc.otherToken,
					})
					require.ErrorIs(t, err, ekuboob.ErrInsufficientDepth)
					reqAmt = uint256.MustFromDecimal(tc.expectedConsumed)
				}
				res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: tc.specifiedToken, Amount: *reqAmt},
					TokenOut:      tc.otherToken,
				})
				require.NoError(t, err)
				require.Equal(t, tc.expectedCalculated, res.TokenAmountOut.Amount.Dec())
				require.Equal(t, baseTakeGas+tc.expectedGasDelta, res.Gas)

				info := res.SwapInfo.(ekuboob.SwapInfo)
				require.Equal(t, tc.expectedStartLevel, info.StartLevel)
				require.Equal(t, tc.expectedLimitLevel, info.LimitLevel)
				require.False(t, info.AllowPartial)
				require.True(t, info.ConsumeAll)
				require.Equal(t, tc.expectedConsumed, info.ConsumedAmount.Dec())

				require.Nil(t, res.RemainingTokenAmountIn)

				hop, err := ekuboob.EncodeYulRouterHop(info)
				require.NoError(t, err)
				require.Equal(t, ekuboob.YulRouterHopTypeLimitOrders, hop[0])
			}
		})
	}
}

func BenchmarkPoolSimulator_CalcAmtOutAndCloneState(b *testing.B) {
	ep := entity.Pool{
		Address:  "0x1111111111111111111111111111111111111111111111111111111111111111",
		Exchange: ekuboob.DexType,
		Type:     ekuboob.DexType,
		Tokens: []*entity.PoolToken{
			{Address: testTokenA, Swappable: true},
			{Address: testTokenB, Swappable: true},
		},
		StaticExtra: `{"core":"` + testCore + `","limitOrders":"` + testLimitOrders + `","dataFetcher":"` + testDataFetcher + `","router":"` + testRouter + `","token0":"` + testTokenA + `","token1":"` + testTokenB + `"}`,
		Extra:       `{"tracked":true,"asks":[{"l":-200,"d":"1000000"},{"l":0,"d":"2000000"},{"l":300,"d":"3000000"}]}`,
	}
	sim, err := ekuboob.NewPoolSimulator(pool.FactoryParams{EntityPool: ep})
	if err != nil {
		b.Fatal(err)
	}
	params := pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(1_500_000)},
		TokenOut:      testTokenA,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		cloned := sim.CloneState()
		out, err := cloned.CalcAmtOut(params)
		if err != nil {
			b.Fatal(err)
		}
		cloned.UpdateState(pool.UpdateStateParams{
			TokenAmountIn:  params.TokenAmountIn,
			TokenAmountOut: *out.TokenAmountOut,
			SwapInfo:       out.SwapInfo,
		})
	}
}

func TestExactInExecutionOfInverseQuote(t *testing.T) {
	t.Parallel()

	// One micro-USDC buys 749929516 wei at the historical ETH ask. Quoting
	// a single wei and then executing the required input consumes all of it.
	ep := makeEntityPool(t, testZero, testUSDC, ekuboob.Extra{
		Tracked: true, Asks: []ekuboob.Level{{Level: -204355, Depth: uint256.NewInt(749929516)}},
	}, 26674532, 0, time.Now().Unix())
	s, err := ekuboob.NewPoolSimulator(pool.FactoryParams{EntityPool: ep, ChainID: valueobject.ChainIDEthereum})
	require.NoError(t, err)
	request := pool.CalcAmtInParams{TokenIn: testUSDC, TokenAmountOut: pool.TokenAmt{Token: testWETH, Amount: *uint256.NewInt(1)}}
	inv, err := s.CalcAmtIn(request)
	require.NoError(t, err)
	require.Equal(t, "1", inv.TokenAmountIn.Amount.Dec())
	require.Nil(t, inv.RemainingTokenAmountOut)
	forward, err := s.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: *inv.TokenAmountIn, TokenOut: testWETH})
	require.NoError(t, err)
	require.Equal(t, "749929516", forward.TokenAmountOut.Amount.Dec())
	require.Equal(t, forward.SwapInfo, inv.SwapInfo)
	require.Equal(t, forward.Gas, inv.Gas)

	request.Limit = swaplimit.NewInventory(ekuboob.DexType, map[string]*uint256.Int{testWETH: uint256.NewInt(1)})
	_, err = s.CalcAmtIn(request)
	require.ErrorIs(t, err, ekuboob.ErrSwapLimitExceeded)

	s.UpdateState(pool.UpdateStateParams{SwapInfo: inv.SwapInfo})
	require.Empty(t, s.CanSwapFrom(testUSDC))
	require.True(t, s.GetReserves()[0].IsZero())
}

func TestRemainderStaysOutsideStrictHop(t *testing.T) {
	t.Parallel()
	ep := makeEntityPool(t, testTokenA, testTokenB, ekuboob.Extra{
		Tracked: true, Asks: []ekuboob.Level{{Level: 0, Depth: uint256.NewInt(20)}},
	}, 1, 0, time.Now().Unix())
	s, err := ekuboob.NewPoolSimulator(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	inv, err := s.CalcAmtIn(pool.CalcAmtInParams{
		TokenIn: testTokenB, TokenAmountOut: pool.TokenAmt{Token: testTokenA, Amount: *uint256.NewInt(24)},
		Limit: swaplimit.NewInventory(ekuboob.DexType, map[string]*uint256.Int{testTokenA: uint256.NewInt(10)}),
	})
	require.NoError(t, err)
	require.Equal(t, "14", inv.RemainingTokenAmountOut.Amount.Dec())
	require.Equal(t, "10", inv.TokenAmountIn.Amount.Dec())
	_, err = s.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(24)}, TokenOut: testTokenA,
	})
	require.ErrorIs(t, err, ekuboob.ErrInsufficientDepth)
	fwd, err := s.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testTokenB, Amount: *uint256.NewInt(20)}, TokenOut: testTokenA,
	})
	require.NoError(t, err)
	for _, v := range []any{inv.SwapInfo, fwd.SwapInfo} {
		info := v.(ekuboob.SwapInfo)
		require.False(t, info.AllowPartial)
		require.True(t, info.ConsumeAll)
		hop, err := ekuboob.EncodeYulRouterHop(info)
		require.NoError(t, err)
		require.Zero(t, hop[67])
	}
}

func TestDefaultBookFreshnessAndTokenMapping(t *testing.T) {
	t.Parallel()
	ep := makeEntityPool(t, testZero, testUSDC, ekuboob.Extra{Tracked: true}, 1, 0, time.Now().Add(-2*time.Minute).Unix())
	params := pool.FactoryParams{EntityPool: ep, ChainID: valueobject.ChainIDEthereum, Opts: pool.FactoryOpts{StaleCheck: true}}
	_, err := ekuboob.NewPoolSimulator(params)
	require.ErrorIs(t, err, ekuboob.ErrStaleState)
	params.Opts.StaleCheck = false
	_, err = ekuboob.NewPoolSimulator(params)
	require.NoError(t, err)
	params.EntityPool.Tokens[0].Address = testTokenB
	_, err = ekuboob.NewPoolSimulator(params)
	require.ErrorIs(t, err, ekuboob.ErrInvalidPool)
}

func TestPoolSimulator_LimitLevelStaysValid(t *testing.T) {
	t.Parallel()
	depth := uint256.NewInt(1_000_000)
	sim, err := ekuboob.NewPoolSimulator(pool.FactoryParams{EntityPool: makeEntityPool(t, testTokenA, testTokenB,
		ekuboob.Extra{
			Tracked: true,
			Asks:    []ekuboob.Level{{Level: 5, Depth: depth}, {Level: ekuboob.MaxLevel - 1, Depth: depth}},
			Bids:    []ekuboob.Level{{Level: -5, Depth: depth}, {Level: ekuboob.MinLevel + 1, Depth: depth}},
		}, 1, 0, 1)})
	require.NoError(t, err)

	for _, tc := range []struct {
		tokenIn, tokenOut string
		near, far         int32
	}{
		{testTokenB, testTokenA, 5 + ekuboob.LimitLevelBuffer, ekuboob.MaxLevel},
		{testTokenA, testTokenB, -5 - ekuboob.LimitLevelBuffer, ekuboob.MinLevel},
	} {
		// The window reaches past the last level filled, on the side of worse prices, and stays in the valid range.
		for amount, limit := range map[string]int32{"1000": tc.near, big256.UMaxU112.Dec(): tc.far} {
			res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
				TokenAmountIn: pool.TokenAmt{Token: tc.tokenIn, Amount: *uint256.MustFromDecimal(amount)},
				TokenOut:      tc.tokenOut,
			})
			require.NoError(t, err)
			require.Equal(t, limit, res.SwapInfo.(ekuboob.SwapInfo).LimitLevel)
		}
	}
}
