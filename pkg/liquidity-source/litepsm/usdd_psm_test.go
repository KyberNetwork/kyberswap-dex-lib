package litepsm

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	usdd = "0x45e51bc23d592eb2dba86da3985299f7895d66ba"
	usdt = "0x55d398326f99059ff775485246999027b3197955"

	// usddPsmVat is bsc UsddPsm 0x939d3fb56cd12d68caa1125cc57a8d2391f7ee29 (USDD <-> USDT, 18 decimals each) as the
	// tracker reads it at block 138100735: tin = tout = 0, rate = spot = RAY, dust 0, and the gemJoin holds
	// 10858845582442897400908462 USDT.
	usddPsmVat = `{"vat":{"jb":"1707367171985377788200214000000000000000000000000000","pb":"0",` +
		`"ink":"10858845579392897400908462","art":"10858845579392897400908462","iArt":"10858845579392897400908462",` +
		`"rate":"1000000000000000000000000000","spot":"1000000000000000000000000000",` +
		`"line":"200000000000000000000000000000000000000000000000000000","dust":"0",` +
		`"debt":"11881048457295046413089113358278261321483598083486991",` +
		`"vLine":"200000000000000000000000000000000000000000000000000000",` +
		`"sell":true,"buy":true,"gLive":true,"uLive":true,"vLive":true}}`
)

const (
	// vat.usdd(usddJoin) / RAY: what buyGem can pay out for at block 138100735.
	usddPsmJoinWad = "1707367171985377788200214"
	// (vat.Line - vat.debt) / rate: what sellGem can mint at block 138100735 (the Vat line binds before the ilk line).
	usddPsmSellHeadroom = "188118951542704953586910886"
)

var bigVatBalance = uint256.MustFromDecimal("1000000000000000000000000000000000000000000000000000000000")

func urnOf1000WithDust500(v *VatState) {
	v.JoinBal = bigVatBalance
	v.UrnInk = uint256.MustFromDecimal("1000000000000000000000")
	v.UrnArt = uint256.MustFromDecimal("1000000000000000000000")
	v.Dust = uint256.MustFromDecimal("500000000000000000000000000000000000000000000000")
}

func amountBig(s string) *big.Int {
	b, ok := new(big.Int).SetString(s, 10)
	if !ok {
		panic(s)
	}
	return b
}

func usddPsmPool(t *testing.T, mutate func(*VatState)) *PoolSimulator {
	t.Helper()
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(usddPsmVat), &extra))
	if mutate != nil {
		mutate(extra.Vat)
	}
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)

	p, err := NewPoolSimulator(entity.Pool{
		Address:  "0x939d3fb56cd12d68caa1125cc57a8d2391f7ee29",
		Exchange: "lite-psm",
		Type:     DexTypeLitePSM,
		Reserves: entity.PoolReserves{"1000000000000000000000000000", "10858845582442897400908462"},
		Tokens: []*entity.PoolToken{
			{Address: usdd, Decimals: 18},
			{Address: usdt, Decimals: 18},
		},
		Extra:       string(extraBytes),
		StaticExtra: `{"mint":true,"gJ":"0xe229fda620b8a9b98ef184830ee3063f0f86b790"}`,
	})
	require.NoError(t, err)
	return p
}

func usddPsmQuote(t *testing.T, p *PoolSimulator, tokenIn, amount string) (*testutil.CalcAmountOutResult, error) {
	t.Helper()
	amountIn, ok := new(big.Int).SetString(amount, 10)
	require.True(t, ok)
	tokenOut := usdd
	if tokenIn == usdd {
		tokenOut = usdt
	}
	return testutil.LegacySim{IPoolSim: p}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: amountIn},
		TokenOut:      tokenOut,
	})
}

// The chain outcomes are eth_calls on the bsc UsddPsm at block 138100735 with the sender funded, and for the last
// two overridden cases with the join's vat balance lifted in the same call (cast, see _brief/OUT.md).
func TestUsddPsmSwapLimits(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mutate  func(*VatState)
		sell    bool
		amount  string
		wantOut string
		wantErr error
	}{
		"buy 1 USDD":                       {amount: "1000000000000000000", wantOut: "1000000000000000000"},
		"buy up to the join's vat balance": {amount: usddPsmJoinWad, wantOut: usddPsmJoinWad},
		"buy above the join's vat balance": {amount: "1707367171985377788200215", wantErr: ErrInsufficientDAIBalance},
		"buy with buyEnabled = 0": {
			mutate: func(v *VatState) { v.BuyEnabled = false }, amount: "1000000000000000000",
			wantErr: ErrBuyGemHalted,
		},
		"buy with the vat caged": {
			mutate: func(v *VatState) { v.VatLive = false }, amount: "1000000000000000000",
			wantErr: ErrVatNotLive,
		},
		"buy up to the urn ink": {
			mutate: func(v *VatState) { v.JoinBal = bigVatBalance },
			amount: "10858845579392897400908462", wantOut: "10858845579392897400908462",
		},
		"buy above the urn ink": {
			mutate: func(v *VatState) { v.JoinBal = bigVatBalance },
			amount: "10858845579392897400908463", wantErr: ErrInsufficientGemBalance,
		},
		"buy leaving dust in the urn": {
			mutate: urnOf1000WithDust500, amount: "600000000000000000000", wantErr: ErrVatDust,
		},
		"buy emptying the urn is not dust": {
			mutate: urnOf1000WithDust500, amount: "1000000000000000000000", wantOut: "1000000000000000000000",
		},
		"buy with an unsafe urn": {
			mutate: func(v *VatState) { v.Spot = new(uint256.Int) },
			amount: "1000000000000000000", wantErr: ErrVatNotSafe,
		},
		"sell 1 USDT":                          {sell: true, amount: "1000000000000000000", wantOut: "1000000000000000000"},
		"sell up to the debt ceiling headroom": {sell: true, amount: usddPsmSellHeadroom, wantOut: usddPsmSellHeadroom},
		"sell above the debt ceiling headroom": {
			sell: true, amount: "188118951542704953586910887", wantErr: ErrVatCeilingExceeded,
		},
		"sell with sellEnabled = 0": {
			mutate: func(v *VatState) { v.SellEnabled = false }, sell: true,
			amount: "1000000000000000000", wantErr: ErrSellGemHalted,
		},
		"sell with the vat caged": {
			mutate: func(v *VatState) { v.VatLive = false }, sell: true,
			amount: "1000000000000000000", wantErr: ErrVatNotLive,
		},
		"sell with an unsafe urn": {
			mutate: func(v *VatState) { v.Spot = new(uint256.Int) }, sell: true,
			amount: "1000000000000000000", wantErr: ErrVatNotSafe,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := usddPsmPool(t, tc.mutate)
			tokenIn := usdd
			if tc.sell {
				tokenIn = usdt
			}
			res, err := usddPsmQuote(t, p, tokenIn, tc.amount)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantOut, res.TokenAmountOut.Amount.String())
		})
	}
}

// UpdateBalance moves what the contract moves in the Vat, so the next quote sees what is left of the limits.
func TestUsddPsmStateAfterSwap(t *testing.T) {
	t.Parallel()
	swap := func(t *testing.T, p *PoolSimulator, tokenIn, amount string) {
		t.Helper()
		res, err := usddPsmQuote(t, p, tokenIn, amount)
		require.NoError(t, err)
		testutil.LegacySim{IPoolSim: p}.UpdateBalance(testutil.UpdateBalanceParams{
			TokenAmountIn:  poolpkg.TokenAmount{Token: tokenIn, Amount: amountBig(amount)},
			TokenAmountOut: *res.TokenAmountOut,
			SwapInfo:       res.SwapInfo,
		})
	}
	remain := func(total, spent string) string {
		a, _ := new(big.Int).SetString(total, 10)
		b, _ := new(big.Int).SetString(spent, 10)
		return a.Sub(a, b).String()
	}

	p := usddPsmPool(t, nil)
	swap(t, p, usdd, "1000000000000000000")
	_, err := usddPsmQuote(t, p, usdd, remain(usddPsmJoinWad, "1000000000000000000"))
	require.NoError(t, err)
	_, err = usddPsmQuote(t, p, usdd, remain(usddPsmJoinWad, "999999999999999999"))
	require.ErrorIs(t, err, ErrInsufficientDAIBalance)

	// sellGem mints: the room under vat.debt <= vat.Line shrinks, and the ilk's Art grows with it.
	p = usddPsmPool(t, nil)
	swap(t, p, usdt, "1000000000000000000")
	_, err = usddPsmQuote(t, p, usdt, remain(usddPsmSellHeadroom, "1000000000000000000"))
	require.NoError(t, err)
	_, err = usddPsmQuote(t, p, usdt, remain(usddPsmSellHeadroom, "999999999999999999"))
	require.ErrorIs(t, err, ErrVatCeilingExceeded)
}

// A sell pays the user out of the psm's vat balance and credits the join (UsddJoin.exit moves the caller's balance
// into the join): what was sold can be bought back, one unit more cannot.
func TestUsddPsmStateAfterSellFundsTheJoin(t *testing.T) {
	t.Parallel()
	sold := "1000000000000000000"
	p := usddPsmPool(t, nil)
	res, err := usddPsmQuote(t, p, usdt, sold)
	require.NoError(t, err)
	testutil.LegacySim{IPoolSim: p}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  poolpkg.TokenAmount{Token: usdt, Amount: amountBig(sold)},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})
	// vat.usdd(usddJoin) / RAY at the fixture, plus the 1 USDT sold
	funded := new(big.Int).Add(amountBig(usddPsmJoinWad), amountBig(sold))
	_, err = usddPsmQuote(t, p, usdd, funded.String())
	require.NoError(t, err)
	_, err = usddPsmQuote(t, p, usdd, new(big.Int).Add(funded, big.NewInt(1)).String())
	require.ErrorIs(t, err, ErrInsufficientDAIBalance)
}

// A clone's UpdateBalance must not move the original's Vat state: with room for one 1 USDT sell under the ilk line
// (1.5e45 rad of headroom), the original still quotes after the clone swapped.
func TestUsddPsmCloneState(t *testing.T) {
	t.Parallel()
	p := usddPsmPool(t, func(v *VatState) {
		// Art * rate + 1.5 RAY leaves room for one 1e18 sell, not two
		v.IlkLine = new(uint256.Int).Add(new(uint256.Int).Mul(v.IlkArt, v.Rate), uint256.MustFromDecimal("1500000000000000000000000000000000000000000000"))
	})
	amount := new(big.Int).SetUint64(1e18)
	testutil.TestCloneState(t, testutil.LegacySim{IPoolSim: p}, testutil.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: usdt, Amount: amount},
		TokenOut:      usdd,
	}, nil)
}

// TestUsddPsmVatMutatorsNonRayRate pins what sell/buy leave in the Vat at rate != RAY. The psm balance moves by
// gemAmt18 * (rate - RAY) on a sell and gemAmt18 * (RAY - rate) on a buy; the expected values are computed with
// big.Int independently of the uint256 credit-then-debit order, so a wrong delta (or a forgotten credit/debit) fails.
func TestUsddPsmVatMutatorsNonRayRate(t *testing.T) {
	t.Parallel()
	ray := new(big.Int).Exp(big.NewInt(10), big.NewInt(27), nil)
	g := big.NewInt(1e18) // gemAmt18
	d := big.NewInt(1e18) // daiAmt
	u := func(b *big.Int) *uint256.Int { return uint256.MustFromDecimal(b.String()) }
	mul := func(a, b *big.Int) *big.Int { return new(big.Int).Mul(a, b) }

	for _, off := range []int64{-1, 1} {
		rate := new(big.Int).Add(ray, big.NewInt(off))
		ink := big.NewInt(2e18)
		psm := mul(g, ray) // 1e45: enough that neither rate offset underflows the psm balance
		join := mul(big.NewInt(2e18), ray)
		debt := mul(ink, rate)
		base := func() *VatState {
			return &VatState{
				JoinBal: u(join), PsmBal: u(psm), UrnInk: u(ink), UrnArt: u(ink), IlkArt: u(ink),
				Rate: u(rate), Debt: u(debt),
			}
		}

		s := base()
		s.sell(u(g), u(d))
		assert.Equal(t, u(new(big.Int).Add(ink, g)).String(), s.UrnInk.String(), "sell ink")
		assert.Equal(t, u(new(big.Int).Add(ink, g)).String(), s.UrnArt.String(), "sell art")
		assert.Equal(t, u(new(big.Int).Add(ink, g)).String(), s.IlkArt.String(), "sell ilkArt")
		assert.Equal(t, u(new(big.Int).Add(debt, mul(g, rate))).String(), s.Debt.String(), "sell debt")
		assert.Equal(t, u(new(big.Int).Sub(new(big.Int).Add(psm, mul(g, rate)), mul(g, ray))).String(), s.PsmBal.String(), "sell psmBal")
		assert.Equal(t, u(new(big.Int).Add(join, mul(d, ray))).String(), s.JoinBal.String(), "sell joinBal")

		b := base()
		b.buy(u(d), u(g))
		assert.Equal(t, u(new(big.Int).Sub(ink, g)).String(), b.UrnInk.String(), "buy ink")
		assert.Equal(t, u(new(big.Int).Sub(ink, g)).String(), b.UrnArt.String(), "buy art")
		assert.Equal(t, u(new(big.Int).Sub(ink, g)).String(), b.IlkArt.String(), "buy ilkArt")
		assert.Equal(t, u(new(big.Int).Sub(debt, mul(g, rate))).String(), b.Debt.String(), "buy debt")
		assert.Equal(t, u(new(big.Int).Add(psm, new(big.Int).Sub(mul(g, ray), mul(g, rate)))).String(), b.PsmBal.String(), "buy psmBal")
		assert.Equal(t, u(new(big.Int).Sub(join, mul(d, ray))).String(), b.JoinBal.String(), "buy joinBal")
	}
}
