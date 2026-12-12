package liquistatefun

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// POC's live curve on Ethereum mainnet as the tracker reads it at block 26615129 (timestamp
// 1797090215, long past the opening window). The buy figures are the curve's own quoteBuy at that
// block; the sell figures follow from BondingCurve.sell's arithmetic on the same state.
const pocPoolJSON = `{
	"address": "0x89fe29295462a4a74113412eec38f5d71efefc6b",
	"exchange": "liquistate-fun",
	"type": "liquistate-fun",
	"timestamp": 1797090215,
	"reserves": ["262739794875574103", "951785784620413214673415540"],
	"tokens": [
		{"address": "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2", "symbol": "WETH", "decimals": 18, "swappable": true},
		{"address": "0xde24e62a995c538f35e8affa7081a50823b9660b", "symbol": "POC", "decimals": 18, "swappable": true}
	],
	"extra": "{\"realQuote\":\"262739794875574103\",\"tokenReserve\":\"951785784620413214673415540\",\"feeBps\":200,\"graduated\":false,\"priceUsd\":\"1473440000000000000000\"}",
	"staticExtra": "{\"coin\":\"0xde24e62a995c538f35e8affa7081a50823b9660b\",\"launchedAt\":1797014759,\"virtualQuote\":\"5186686122502610632\",\"launchSupply\":\"1000000000000000000000000000\",\"gradMcapUsd\":\"50000000000000000000000\"}",
	"blockNumber": 26615129
}`

const (
	weth        = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"
	poc         = "0xde24e62a995c538f35e8affa7081a50823b9660b"
	pocCurve    = "0x89fe29295462a4a74113412eec38f5d71efefc6b"
	pocLaunched = 1797014759
	fixtureNow  = 1797090215
)

func newPOC(t testing.TB) *PoolSimulator {
	t.Helper()
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(pocPoolJSON), &ep))
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

func atTime(t testing.TB, now uint64) {
	t.Helper()
	prev := nowUnix
	nowUnix = func() uint64 { return now }
	t.Cleanup(func() { nowUnix = prev })
}

func bigStr(s string) *big.Int {
	v, ok := new(big.Int).SetString(s, 10)
	if !ok {
		panic("bad number " + s)
	}
	return v
}

func swap(sim *PoolSimulator, in, out, amount string) (*pool.CalcAmountOutResult, error) {
	return sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: in, Amount: bigStr(amount)},
		TokenOut:      out,
	})
}

func TestBuy_MatchesQuoteBuy(t *testing.T) {
	atTime(t, fixtureNow)
	cases := []struct{ amountIn, tokenOut, fee, newQuote, newToken string }{
		{"1000000000000000", "171134055530434112975386", "20000000000000",
			"263719794875574103", "951614650564882780560440154"},
		{"10000000000000000", "1708575690115352348259625", "200000000000000",
			"272539794875574103", "950077208930297862325155915"},
		{"50000000000000000", "8481973595206392335688031", "1000000000000000",
			"311739794875574103", "943303811025206822337727509"},
		{"500000000000000000", "78521904465452513456783493", "10000000000000000",
			"752739794875574103", "873263880154960701216632047"},
		{"5000000000000000000", "450628893029603951452295035", "100000000000000000",
			"5162739794875574103", "501156891590809263221120505"},
	}
	for _, c := range cases {
		res, err := swap(newPOC(t), weth, poc, c.amountIn)
		require.NoError(t, err)
		assert.Equal(t, c.tokenOut, res.TokenAmountOut.Amount.String(), "quoteBuy(%s)", c.amountIn)
		assert.Equal(t, c.fee, res.Fee.Amount.String())
		assert.Equal(t, weth, res.Fee.Token)
		assert.EqualValues(t, defaultGas.Buy, res.Gas)
		si := res.SwapInfo.(*SwapInfo)
		assert.True(t, si.IsBuy)
		assert.False(t, si.NewGraduated)
		assert.Equal(t, pocCurve, si.Curve)
		assert.Equal(t, poc, si.Coin)
		assert.Equal(t, c.newQuote, si.NewRealQuote.Dec())
		assert.Equal(t, c.newToken, si.NewTokenReserve.Dec())
	}
}

func TestSell_MatchesTheCurve(t *testing.T) {
	atTime(t, fixtureNow)
	cases := []struct{ tokenIn, quoteOut, fee, newQuote, newToken string }{
		{"1000000000000000000000000", "5605076697442788", "114389320355975",
			"257020328857775340", "952785784620413214673415540"},
		{"10000000000000000000000000", "55526266705411172", "1133189116436962",
			"206080339053725969", "961785784620413214673415540"},
		{"40000000000000000000000000", "215386728942664567", "4395647529442134",
			"42957418403467402", "991785784620413214673415540"},
	}
	for _, c := range cases {
		res, err := swap(newPOC(t), poc, weth, c.tokenIn)
		require.NoError(t, err)
		assert.Equal(t, c.quoteOut, res.TokenAmountOut.Amount.String())
		assert.Equal(t, c.fee, res.Fee.Amount.String())
		assert.EqualValues(t, defaultGas.Sell, res.Gas)
		si := res.SwapInfo.(*SwapInfo)
		assert.False(t, si.IsBuy)
		assert.Equal(t, c.newQuote, si.NewRealQuote.Dec())
		assert.Equal(t, c.newToken, si.NewTokenReserve.Dec())
	}
	// gross past the real ETH the curve holds reverts on chain
	_, err := swap(newPOC(t), poc, weth, "60000000000000000000000000")
	assert.ErrorIs(t, err, ErrInsufficientRealQuote)
}

func TestGraduatingBuy(t *testing.T) {
	atTime(t, fixtureNow)
	// 7.976836762749091937 ETH is the smallest buy that lifts the market cap to $50K at the fixture's
	// oracle price; one wei less does not.
	res, err := swap(newPOC(t), weth, poc, "7976836762749091936")
	require.NoError(t, err)
	assert.False(t, res.SwapInfo.(*SwapInfo).NewGraduated)

	sim := newPOC(t)
	res, err = swap(sim, weth, poc, "7976836762749091937")
	require.NoError(t, err)
	assert.True(t, res.SwapInfo.(*SwapInfo).NewGraduated)
	assert.EqualValues(t, defaultGas.Buy+defaultGas.Graduation, res.Gas)

	sim.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: res.SwapInfo})
	_, err = swap(sim, weth, poc, "1000000000000000")
	assert.ErrorIs(t, err, ErrGraduated)
	_, err = swap(sim, poc, weth, "1000000000000000000000")
	assert.ErrorIs(t, err, ErrGraduated)
}

func TestYoungCurvesAndOracle(t *testing.T) {
	atTime(t, pocLaunched+minCurveAge-1)
	_, err := swap(newPOC(t), weth, poc, "1000000000000000")
	assert.ErrorIs(t, err, ErrCurveTooYoung)
	_, err = swap(newPOC(t), poc, weth, "1000000000000000000000")
	assert.ErrorIs(t, err, ErrCurveTooYoung)

	atTime(t, fixtureNow)
	sim := newPOC(t)
	sim.curve.priceUsd.Clear()
	_, err = swap(sim, weth, poc, "1000000000000000")
	assert.ErrorIs(t, err, ErrOraclePrice, "a buy reads the oracle after the trade and reverts with it")
	_, err = swap(sim, poc, weth, "1000000000000000000000")
	assert.NoError(t, err, "a sell never reads the oracle")
}

// The opening fee: 99% at launch, falling linearly to zero after five seconds, taken before the
// coin's fee. BondingCurve.snipeBps truncates.
func TestOpeningFee(t *testing.T) {
	c := newPOC(t).curve
	for elapsed, want := range map[uint64]uint64{0: 9900, 1: 7920, 2: 5940, 3: 3960, 4: 1980, 5: 0, 6: 0} {
		assert.Equal(t, want, c.openingFeeBpsAt(pocLaunched+elapsed), "elapsed %d", elapsed)
	}
	amount := uint256.NewInt(1e18)
	regular, opening, err := c.feeParts(amount, pocLaunched+1)
	require.NoError(t, err)
	assert.Equal(t, "792000000000000000", opening.Dec())
	// 2% of the remaining 0.208 ETH
	assert.Equal(t, "4160000000000000", regular.Dec())
	out, _, _, err := c.quoteBuy(amount, pocLaunched+1)
	require.NoError(t, err)
	var net uint256.Int
	net.SetUint64(1e18 - 792000000000000000 - 4160000000000000)
	q, _ := c.quoteReserve()
	var den, want uint256.Int
	den.Add(&q, &net)
	want.MulDivOverflow(&c.tokenReserve, &net, &den)
	assert.Equal(t, want.Dec(), out.Dec())
}

func TestCalcAmountIn(t *testing.T) {
	atTime(t, fixtureNow)
	testutil.TestCalcAmountIn(t, newPOC(t))
}

func TestCloneState(t *testing.T) {
	atTime(t, fixtureNow)
	sim := newPOC(t)
	testutil.TestCloneState(t, sim, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: weth, Amount: bigStr("10000000000000000")},
		TokenOut:      poc,
	}, nil)
}

func TestMetaAndNative(t *testing.T) {
	sim := newPOC(t)
	assert.Equal(t, "", sim.GetApprovalAddress(weth, poc), "a buy is paid as msg.value")
	assert.Equal(t, pocCurve, sim.GetApprovalAddress(poc, weth))
	assert.True(t, sim.SwapReceiveNativeIn(weth, poc, 1))
	assert.False(t, sim.SwapReceiveNativeIn(poc, weth, 1))
	assert.True(t, sim.SwapReturnNativeOut(poc, weth, 1))
	meta := sim.GetMetaInfo(weth, poc).(PoolMeta)
	assert.True(t, meta.IsBuy)
	assert.EqualValues(t, 26615129, meta.BlockNumber)
}
