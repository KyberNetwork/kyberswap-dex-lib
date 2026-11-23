package monolith

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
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

func calc(sim *PoolSimulator, in, out, amt string) (*pool.CalcAmountOutResult, error) {
	a, _ := new(big.Int).SetString(amt, 10)
	return sim.CalcAmountOut(pool.CalcAmountOutParams{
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
	sim.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: res.SwapInfo})
	assert.True(t, sim.FreePsmAssets.Lt(free0), "sell drains PSM assets")
	assert.True(t, cloned.FreePsmAssets.Eq(free0), "clone is untouched")

	res, err = calc(sim, usds, invCoin, "5000000000000000000000")
	require.NoError(t, err)
	sim.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: res.SwapInfo})
	// Sell debits the pre-rounding 5000e18, buy credits the vault-rounded 4999...999.
	assert.Equal(t, free0.Sub(free0, uint256.NewInt(1)).Dec(), sim.FreePsmAssets.Dec())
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
	sim.Extra.Deadline = sim.Deadline
	res, err := calc(sim, usds, invCoin, "5000000000000000000000")
	require.NoError(t, err)
	// vault rounding leaves 4999999999999999999999; fee = floor(x * 50 / 10000).
	assert.Equal(t, "4975000000000000000000", res.TokenAmountOut.Amount.String())
}
