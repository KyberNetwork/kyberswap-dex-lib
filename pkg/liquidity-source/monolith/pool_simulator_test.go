package monolith

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	invCoin = "0x5377680b5986296aa4f9e684e5315a4f24832e56"
	usds    = "0xdc035d45d973e3ec169d2276ddab16f1e407384f"
	// Mainnet fork state of the invUSD Lender (block 26475328) and the chain results at
	// block timestamp forkNow, taken with eth_call of Lender.buy / Lender.sell.
	forkNow = 1795406566
)

func newInvUSD(t *testing.T) *PoolSimulator {
	t.Helper()
	nowFn = func() uint64 { return forkNow }
	t.Cleanup(func() { nowFn = defaultNow })
	sim, err := NewPoolSimulator(entity.Pool{
		Address: "0xf8b349da9244253288f6853835e6582955fd49c9", Exchange: "monolith", Type: DexType,
		Reserves: []string{"343004598155671833799163", "108888246741602924949284"},
		Tokens:   []*entity.PoolToken{{Address: invCoin, Decimals: 18}, {Address: usds, Decimals: 18}},
		StaticExtra: `{"v":"0xa3931d71877c0e7a3148cb7eb4463524fec27fbd","d":18,` +
			`"min":"999999999999999983222784","t":1777028567}`,
		Extra: `{"free":"108888246741602924949284","deadline":1903172567,` +
			`"chi":"1117298064075150505242836233","rho":1795406411,"ssr":"1000000001182641576793209935",` +
			`"vts":"1851162781644173036175811619","shares":"97529049670718942719772"}`,
	})
	require.NoError(t, err)
	return sim
}

func calc(sim *PoolSimulator, in, out, amt string) (*testutil.CalcAmountOutResult, error) {
	a, _ := new(big.Int).SetString(amt, 10)
	return testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: in, Amount: a}, TokenOut: out})
}

func TestCalcAmountOutMatchesChain(t *testing.T) {
	sim := newInvUSD(t)
	for _, tc := range []struct{ name, in, out, amt, want string }{
		{"buy 123.45", usds, invCoin, "123456789012345678901", "123456789012345678900"},
		{"buy 5000", usds, invCoin, "5000000000000000000000", "4999999999999999999999"},
		{"buy 1e6", usds, invCoin, "1000000000000000000000000", "999999999999999999999999"},
		{"buy 999 wei", usds, invCoin, "999", "998"},
		{"sell 123.45", invCoin, usds, "123456789012345678901", "123456789012345678900"},
		{"sell 77777", invCoin, usds, "77777777777777777777777", "77777777777777777777776"},
		{"sell 999 wei", invCoin, usds, "999", "998"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := calc(sim, tc.in, tc.out, tc.amt)
			require.NoError(t, err)
			assert.Equal(t, tc.want, res.TokenAmountOut.Amount.String())
		})
	}
}

func TestCalcAmountOutRejects(t *testing.T) {
	sim := newInvUSD(t)
	// Chain reverts: free PSM assets underflow on sell, vault rounds to zero.
	_, err := calc(sim, invCoin, usds, "1000000000000000000000000")
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
	_, err = calc(sim, invCoin, usds, "1")
	assert.ErrorIs(t, err, ErrZeroAmount)
	_, err = calc(sim, usds, invCoin, "1")
	assert.ErrorIs(t, err, ErrZeroAmount)

	sim.Deadline = forkNow
	_, err = calc(sim, usds, invCoin, "1000000000000000000")
	assert.ErrorIs(t, err, ErrDeadlinePassed)
	_, err = calc(sim, invCoin, usds, "1000000000000000000")
	assert.NoError(t, err, "sell has no deadline")

	sim = newInvUSD(t)
	sim.VaultTotalSupply = sim.VaultMinTotalSupply
	_, err = calc(sim, usds, invCoin, "1000000000000000000")
	assert.ErrorIs(t, err, ErrVaultSupplyTooLow)
}

func TestUpdateBalance(t *testing.T) {
	sim := newInvUSD(t)
	cloned := sim.CloneState().(*PoolSimulator)
	free0 := sim.FreePsmAssets.Clone()

	res, err := calc(sim, invCoin, usds, "5000000000000000000000")
	require.NoError(t, err)
	sim.UpdateState(pool.UpdateStateParams{SwapInfo: res.SwapInfo})
	assert.True(t, sim.FreePsmAssets.Lt(free0), "sell drains PSM assets")
	assert.True(t, cloned.FreePsmAssets.Eq(free0), "clone is untouched")

	res, err = calc(sim, usds, invCoin, "5000000000000000000000")
	require.NoError(t, err)
	sim.UpdateState(pool.UpdateStateParams{SwapInfo: res.SwapInfo})
	// Sell debits the pre-rounding 5000e18, buy credits the vault-rounded 4999...999.
	assert.Equal(t, free0.Sub(free0, uint256.NewInt(1)).Dec(), sim.FreePsmAssets.Dec())
}

func TestCalcAmountIn(t *testing.T) {
	for name, sim := range map[string]func(*testing.T) *PoolSimulator{"susds": newInvUSD, "spark": newGoldUSD} {
		t.Run(name, func(t *testing.T) { testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: sim(t)}) })
	}
}

// Above the liquidity limit the exact-out quote fills what the pool holds and reports the rest.
func TestCalcAmountInPartialFill(t *testing.T) {
	sim := newInvUSD(t)
	want, _ := new(big.Int).SetString("1000000000000000000000000", 10)
	res, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: usds, Amount: want}, TokenIn: invCoin})
	require.NoError(t, err)
	assert.Equal(t, sim.FreePsmAssets.Dec(), res.TokenAmountIn.Amount.String())
	assert.Positive(t, res.RemainingTokenAmountOut.Amount.Sign())

	sim.Deadline = forkNow
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: invCoin, Amount: want}, TokenIn: usds})
	assert.ErrorIs(t, err, ErrDeadlinePassed, "the rejection reason survives the search")
}

func TestChiMatchesChain(t *testing.T) {
	// sUSDS.convertToAssets(1e27) on the fork at block timestamp forkNow.
	chi, _ := uint256.FromDecimal("1117298064075150505242836233")
	ssr, _ := uint256.FromDecimal("1000000001182641576793209935")
	got, err := chiAt(chi, ssr, 1795406411, forkNow)
	require.NoError(t, err)
	assert.Equal(t, "1117298268886456514161155360", got.Dec())
}

func TestBuyFeeBps(t *testing.T) {
	const deploy, deadline = 1000, 2000 // halfway at 1500
	assert.Equal(t, uint64(0), buyFeeBps(deploy, deadline, 1499))
	assert.Equal(t, uint64(0), buyFeeBps(deploy, deadline, 1500))
	assert.Equal(t, uint64(50), buyFeeBps(deploy, deadline, 1750))
	assert.Equal(t, uint64(99), buyFeeBps(deploy, deadline, 1995))
	assert.Equal(t, uint64(0), buyFeeBps(deploy, deadline, 2000))
}

func TestBuyAppliesFee(t *testing.T) {
	sim := newInvUSD(t)
	sim.DeployTimestamp = forkNow - 1500
	sim.Deadline = forkNow + 500 // 50% into the ramp: 50 bps
	res, err := calc(sim, usds, invCoin, "5000000000000000000000")
	require.NoError(t, err)
	// vault rounding leaves 4999999999999999999999; fee = floor(x * 50 / 10000).
	assert.Equal(t, "4975000000000000000000", res.TokenAmountOut.Amount.String())
}

const (
	goldCoin = "0x581027db34f8357296b2976a6990560e114b8309"
	// Spark-vault (sUSDC) Lender state and chain results on a mainnet fork after a 2M USDC buy
	// (block 26475383, block timestamp sparkNow), taken with eth_call of Lender.buy / sell.
	sparkNow = 1795407487
)

func newGoldUSD(t *testing.T) *PoolSimulator {
	t.Helper()
	nowFn = func() uint64 { return sparkNow }
	t.Cleanup(func() { nowFn = defaultNow })
	sim, err := NewPoolSimulator(entity.Pool{
		Address: "0xe29aa8682b1d364087f9646cb8f0cba4c42fd442", Exchange: "monolith", Type: DexType,
		Reserves: []string{"1999999999999000000000000", "1999999999999"},
		Tokens:   []*entity.PoolToken{{Address: goldCoin, Decimals: 18}, {Address: usdcAddr, Decimals: 6}},
		StaticExtra: `{"v":"0xbc65ad17c5c0a2a4d159fa5a503f4992c7b545fe","su":"0xa3931d71877c0e7a3148cb7eb4463524fec27fbd",` +
			`"lp":"0xf6e72db5454dd049d0788e411b06cfaf16853042","dai":"0x6b175474e89094c44da98b954eedeac495271d0f",` +
			`"pk":"0x37305b1cd40574e4c5ce33f8e8306be057fd7341","d":6,"min":"999999999999999983222784","t":1791417587}`,
		Extra: `{"free":"1999999999999","deadline":1822953587,"chi":"1117299467363690105237561621","rho":1795407473,` +
			`"ssr":"1000000001182641576793209935","vts":"74671749791340497976370896","shares":"1790030388825902536217243",` +
			`"tin":"0","tout":"0","psmDai":"785692035709364270548465826","pocket":"1758131370448594"}`,
	})
	require.NoError(t, err)
	return sim
}

const usdcAddr = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"

func TestSparkVaultMatchesChain(t *testing.T) {
	sim := newGoldUSD(t)
	for _, tc := range []struct{ name, in, out, amt, want string }{
		{"buy 999999", usdcAddr, goldCoin, "999999", "999998000000000000"},
		{"buy 123.456789", usdcAddr, goldCoin, "123456789", "123456788000000000000"},
		{"buy 777777", usdcAddr, goldCoin, "777777777777", "777777777776000000000000"},
		{"buy 2.5M", usdcAddr, goldCoin, "2500000000000", "2499999999999000000000000"},
		{"sell 1", goldCoin, usdcAddr, "1000000000000000000", "999999"},
		{"sell 123.45", goldCoin, usdcAddr, "123456789012345678901", "123456788"},
		{"sell 777777", goldCoin, usdcAddr, "777777777777777777777777", "777777777776"},
		{"sell 1.5M", goldCoin, usdcAddr, "1500000000000000000000000", "1499999999999"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := calc(sim, tc.in, tc.out, tc.amt)
			require.NoError(t, err)
			assert.Equal(t, tc.want, res.TokenAmountOut.Amount.String())
			assert.Equal(t, lo.Ternary(tc.in == usdcAddr, sparkBuyGas, sparkSellGas), res.Gas)
		})
	}
}

func TestSparkVaultRejects(t *testing.T) {
	sim := newGoldUSD(t)
	// Chain: sell reverts on freePsmAssets underflow; buy reverts when the Lite PSM lacks DAI.
	_, err := calc(sim, goldCoin, usdcAddr, "2000000000000000000000000")
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
	_, err = calc(sim, usdcAddr, goldCoin, "800000000000000")
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
	// Chain returns 0 for sub-wei USDC outputs; the simulator refuses a zero output.
	_, err = calc(sim, goldCoin, usdcAddr, "999999999999")
	assert.ErrorIs(t, err, ErrZeroAmount)

	sim.Tin = uint256.NewInt(1).Lsh(uint256.NewInt(1), 255)
	_, err = calc(sim, usdcAddr, goldCoin, "1000000")
	assert.ErrorIs(t, err, ErrPsmHalted, "tin >= WAD halts the vault deposit")

	sim = newGoldUSD(t)
	sim.Tout = new(uint256.Int).SetAllOne()
	_, err = calc(sim, goldCoin, usdcAddr, "1000000000000000000")
	assert.ErrorIs(t, err, ErrPsmHalted, "halted tout reverts the vault redeem")
	res, err := calc(sim, usdcAddr, goldCoin, "1000000")
	require.NoError(t, err, "buy falls back to convertToAssets when previewRedeem reverts")
	assert.Equal(t, "999999000000000000", res.TokenAmountOut.Amount.String())

	sim = newGoldUSD(t)
	sim.PsmPocket = uint256.NewInt(5)
	_, err = calc(sim, goldCoin, usdcAddr, "1000000000000000000")
	assert.ErrorIs(t, err, ErrInsufficientLiquidity, "pocket USDC caps sells")
}

func TestSparkVaultFees(t *testing.T) {
	sim := newGoldUSD(t)
	sim.Tin = uint256.NewInt(1e15) // 0.1%: USDS out = 1e18 - floor(1e18 * 1e15 / 1e18)
	res, err := calc(sim, usdcAddr, goldCoin, "1000000")
	require.NoError(t, err)
	assert.Equal(t, "998999000000000000", res.TokenAmountOut.Amount.String())

	sim = newGoldUSD(t)
	sim.Tout = uint256.NewInt(1e15) // redeem pays floor(usds * 1e6 / (1e18 + tout))
	res, err = calc(sim, goldCoin, usdcAddr, "1000000000000000000")
	require.NoError(t, err)
	assert.Equal(t, "999000", res.TokenAmountOut.Amount.String())
}

func TestSparkUpdateBalance(t *testing.T) {
	sim := newGoldUSD(t)
	dai0, pocket0 := sim.PsmDai.Clone(), sim.PsmPocket.Clone()
	res, err := calc(sim, usdcAddr, goldCoin, "1000000000")
	require.NoError(t, err)
	sim.UpdateState(pool.UpdateStateParams{SwapInfo: res.SwapInfo})
	assert.Equal(t, new(uint256.Int).Sub(dai0, u256.TenPow(21)).Dec(), sim.PsmDai.Dec())
	assert.Equal(t, new(uint256.Int).Add(pocket0, uint256.NewInt(1_000_000_000)).Dec(), sim.PsmPocket.Dec())
}
