package fxsave

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	fxUSD  = "0x085780639cc2cacd35e474e71f4d000e2405d8f6"
	usdc   = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	fxSave = "0x7743e50f534a7f9f1791dde7dcd89f7783eefc39"
)

// tracked at ethereum block 26626493
func newSim(t *testing.T, price string) *PoolSimulator {
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(`{"address":"0x65c9a641afceb9c0e6034e558a319488fa0fa3be","exchange":"fxsave",
		"type":"fxsave","reserves":["5213378166331273659152324","18280893114450","19906559923343521697989252"],
		"tokens":[{"address":"`+fxUSD+`"},{"address":"`+usdc+`"},{"address":"`+fxSave+`"}],"blockNumber":26626493}`), &p))
	p.Extra = `{"price":"` + price + `","yield":"5213378166331273659152324","stable":"18280893114450",
		"baseSupply":"23209965838481165088694937","saveSupply":"19906559923343521697989252",
		"saveAssets":"22355537366252612772074357"}`
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	return sim
}

const livePrice = "999892810000000000000000000000"

// expected values are FxSaveHelper.quoteFxSave at the same block
func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: newSim(t, livePrice)}, map[int]map[int]map[string]string{
		idxFxUSD: {idxFxSave: {
			"1":                         "",
			"1000000000000000000":       "879751159195853947",
			"1234567890123456789012":    "1086112532442090757789",
			"1000000000000000000000000": "879751159195853947364466",
		}},
		idxUSDC: {idxFxSave: {
			"1":             "879656858668",
			"1000000":       "879656858669099743",
			"1234567891":    "1085996112810795537546",
			"1000000000000": "879656858669099743779848",
		}},
		idxFxSave: {idxUSDC: {"1000000000000000000": ""}},
	})
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: newSim(t, livePrice)})
}

// consecutive deposits on an anvil fork of the same block; the fork's later timestamps
// accrue a few units of USDC strategy interest, hence the tolerance.
func TestPoolSimulator_UpdateBalance(t *testing.T) {
	t.Parallel()
	sim := newSim(t, livePrice)
	original := sim.CloneState().(*PoolSimulator)
	quote := func(s testutil.LegacyPoolSim, token, amount string) (*testutil.CalcAmountOutResult, pool.TokenAmount) {
		in := pool.TokenAmount{Token: token, Amount: bignumber.NewBig(amount)}
		res, err := testutil.QuoteOut(s, testutil.CalcAmountOutParams{TokenAmountIn: in, TokenOut: fxSave})
		require.NoError(t, err)
		return res, in
	}

	for _, step := range []struct{ token, in, out string }{
		{usdc, "1000000000000", "879656842671959227803568"},
		{fxUSD, "500000000000000000000000", "439875566994777680284328"},
		{usdc, "1234567891", "1085996079838810237218"},
	} {
		res, in := quote(testutil.LegacySim{IPoolSim: sim}, step.token, step.in)
		want, _ := new(big.Float).SetInt(bignumber.NewBig(step.out)).Float64()
		got, _ := res.TokenAmountOut.Amount.Float64()
		assert.InEpsilon(t, want, got, 1e-7)
		// deposits keep both share prices, so assert the state itself, not only the next quote
		shares := res.SwapInfo.(SwapInfo).Shares.ToBig()
		want4 := fields(sim)
		idx := sim.GetTokenIndex(step.token) // 0: yield, 1: stable
		want4[idx] = new(big.Int).Add(want4[idx], in.Amount)
		want4[2].Add(want4[2], shares)
		want4[3].Add(want4[3], res.TokenAmountOut.Amount)
		want4[4].Add(want4[4], shares)
		testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut,
			SwapInfo: res.SwapInfo})
		assert.Equal(t, want4, fields(sim))
	}

	assert.Equal(t, fields(newSim(t, livePrice)), fields(original), "clone must keep its state")
}

// fields lists the mutable state in order: yield, stable, baseSupply, saveSupply, saveAssets.
func fields(s *PoolSimulator) []*big.Int {
	return []*big.Int{s.YieldBalance.ToBig(), s.StableBalance.ToBig(), s.BaseSupply.ToBig(),
		s.SaveSupply.ToBig(), s.SaveAssets.ToBig()}
}

func TestPoolSimulator_DepositClosed(t *testing.T) {
	t.Parallel()
	sim := newSim(t, "0")
	for _, token := range []string{fxUSD, usdc} {
		_, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: token, Amount: big.NewInt(1e18)}, TokenOut: fxSave})
		assert.ErrorIs(t, err, ErrDepositClosed)
	}
}
