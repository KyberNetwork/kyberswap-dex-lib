package upshiftvaultv2

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	ausd   = "0x00000000efe302beaa2b3e6e1b18d08d69a9012a"
	earnLP = "0x103222f020e98bba0ad9809a011fdf8e6f067496"
	vault  = "0x36edbf0c834591bfdfcac0ef9605528c75c406aa"
)

func u(s string) *uint256.Int { return uint256.MustFromDecimal(s) }

// earnExtra is monad earnAUSD at block 113871528. TotalAssets is net of the 80565555 collectable
// fees, Valuation (the previewDeposit denominator) is not.
func earnExtra() Extra {
	return Extra{
		Supply: u("17570622702819"), Valuation: u("18407691390778"), TotalAssets: u("18407610825223"),
		MaxDeposit: u("10000000000000000"), DepositCap: u("10000000000000000"),
	}
}

func newSim(t *testing.T, e Extra) *PoolSimulator {
	t.Helper()
	extraBytes, err := json.Marshal(e)
	require.NoError(t, err)
	r := e.Reserves()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Address: vault, Exchange: DexType, Type: DexType,
		Reserves: []string{r[0].String(), r[1].String()},
		Tokens:   []*entity.PoolToken{{Address: ausd, Decimals: 6, Swappable: true}, {Address: earnLP, Decimals: 18, Swappable: true}},
		Extra:    string(extraBytes), BlockNumber: 113871528,
	}})
	require.NoError(t, err)
	return sim
}

func quote(sim *PoolSimulator, amount string) (*pool.CalcAmountOutResult, error) {
	a, _ := new(big.Int).SetString(amount, 10)
	return sim.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: ausd, Amount: a}, TokenOut: earnLP})
}

// Expected values are vault.previewDeposit at the same block.
func TestCalcAmountOut_MatchesPreviewDeposit(t *testing.T) {
	t.Parallel()
	sim := newSim(t, earnExtra())
	for amount, want := range map[string]string{
		"999999": "954525", "1000000": "954526", "123456789": "117842732",
		"1000000000000": "954526145066", "5000000000000": "4772630725334",
	} {
		res, err := quote(sim, amount)
		require.NoError(t, err, amount)
		assert.Equal(t, want, res.TokenAmountOut.Amount.String(), amount)
	}
}

func TestCalcAmountOut_Rejects(t *testing.T) {
	t.Parallel()
	paused, gated := earnExtra(), earnExtra()
	paused.DepositsPaused, gated.SenderGated = true, true
	empty := earnExtra()
	empty.Supply = new(uint256.Int)

	for name, tc := range map[string]struct {
		extra  Extra
		amount string
		err    error
	}{
		"paused":      {paused, "1000000", ErrDepositsPaused},
		"sender gate": {gated, "1000000", ErrSenderGated},
		"empty vault": {empty, "1000000", ErrNoSupply},
		"zero shares": {earnExtra(), "1", ErrInsufficientShr},
		"max deposit": {earnExtra(), "10000000000000001", ErrMaxDeposit},
	} {
		_, err := quote(newSim(t, tc.extra), tc.amount)
		assert.ErrorIs(t, err, tc.err, name)
	}
}

// Fork-verified: the cap is compared against TotalAssets (net of fees), allowing exactly
// DepositCap-TotalAssets and rejecting one more.
func TestCalcAmountOut_DepositCapUsesTotalAssets(t *testing.T) {
	t.Parallel()
	e := earnExtra()
	e.DepositCap = u("18407610825223")
	e.DepositCap.AddUint64(e.DepositCap, 200000000)
	sim := newSim(t, e)

	_, err := quote(sim, "200000000")
	assert.NoError(t, err)
	_, err = quote(sim, "200000001")
	assert.ErrorIs(t, err, ErrDepositCap)
}

// UpdateBalance must move the supply and both totals so a second deposit sees the first.
func TestUpdateBalance_Sequential(t *testing.T) {
	t.Parallel()
	e := earnExtra()
	e.DepositCap = u("18407610825223")
	e.DepositCap.AddUint64(e.DepositCap, 300000000)
	sim := newSim(t, e)
	clone := sim.CloneState()

	in := pool.TokenAmount{Token: ausd, Amount: big.NewInt(200000000)}
	res, err := quote(sim, "200000000")
	require.NoError(t, err)
	sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})

	// 100000001 of headroom is left, so one more unit fails.
	_, err = quote(sim, "100000001")
	assert.ErrorIs(t, err, ErrDepositCap)
	res2, err := quote(sim, "100000000")
	require.NoError(t, err)
	// supply and valuation grew by shares and amount
	S, V := big.NewInt(17570622702819), big.NewInt(18407691390778)
	S.Add(S, res.TokenAmountOut.Amount)
	V.Add(V, big.NewInt(200000000))
	want := new(big.Int).Mul(big.NewInt(100000000), S)
	want.Div(want, V)
	assert.Equal(t, want.String(), res2.TokenAmountOut.Amount.String())

	// the clone taken before is untouched
	_, err = quote(clone.(*PoolSimulator), "300000000")
	assert.NoError(t, err)
}

// sentExtra is ethereum sentUSD at block 26734380, with the idle balance lowered to 50,000 USDC.
func sentExtra() Extra {
	return Extra{
		Supply: u("117699071035543"), Valuation: u("124525904818375"), TotalAssets: u("124525743592320"),
		MaxDeposit: u("100000000000000"), DepositCap: u("1000000000000000"),
		Redeem: &Redeem{FeeBps: u("20"), MaxAmount: u("100000000000000"), Idle: u("50000000000")},
	}
}

func redeem(sim *PoolSimulator, shares string) (*pool.CalcAmountOutResult, error) {
	a, _ := new(big.Int).SetString(shares, 10)
	return sim.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: earnLP, Amount: a}, TokenOut: ausd})
}

// 47353638499 shares is the largest redemption the fork accepted; one more reverted on transfer.
func TestRedeem_IdleIsTheLimit(t *testing.T) {
	t.Parallel()
	sim := newSim(t, sentExtra())
	res, err := redeem(sim, "47353638499")
	require.NoError(t, err)
	assert.False(t, res.TokenAmountOut.Amount.Cmp(big.NewInt(50000000000)) > 0)
	_, err = redeem(sim, "47353638500")
	assert.ErrorIs(t, err, ErrIdleBalance)
}

// Values are the fork's instantRedeem outputs: shares*totalAssets/supply less 20 bps.
func TestRedeem_MatchesChain(t *testing.T) {
	t.Parallel()
	e := sentExtra()
	e.Supply, e.Valuation, e.TotalAssets = u("117514383224109"), u("124897973853047"), u("124897971914051")
	res, err := redeem(newSim(t, e), "1000000000")
	require.NoError(t, err)
	assert.Equal(t, "1060705699", res.TokenAmountOut.Amount.String()) // previewRedemption(1e9, true)
	assert.Equal(t, "2125662", res.Fee.Amount.String())
}

// A second swap must see the first one's supply, totals and idle balance, in both directions.
func TestUpdateBalance_Redeem(t *testing.T) {
	t.Parallel()
	for keepFee, wantTotal := range map[bool]string{false: "124504583570836", true: "124504625890878"} {
		e := sentExtra()
		e.Redeem.KeepFee = keepFee
		sim := newSim(t, e)
		clone := sim.CloneState()

		res, err := redeem(sim, "20000000000")
		require.NoError(t, err)
		sim.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: earnLP, Amount: big.NewInt(20000000000)},
			TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo,
		})
		assert.Equal(t, wantTotal, sim.TotalAssets.Dec(), "keepFee %v", keepFee)
		assert.Equal(t, "117679071035543", sim.Supply.Dec())
		_, err = redeem(sim, "47353638499")
		assert.ErrorIs(t, err, ErrIdleBalance)
		_, err = redeem(clone.(*PoolSimulator), "47353638499")
		assert.NoError(t, err)

		// a deposit refills the idle balance
		in := pool.TokenAmount{Token: ausd, Amount: big.NewInt(30000000000)}
		dep, err := quote(sim, "30000000000")
		require.NoError(t, err)
		sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: in, TokenAmountOut: *dep.TokenAmountOut, SwapInfo: dep.SwapInfo})
		_, err = redeem(sim, "47353638499")
		assert.NoError(t, err)
	}
}

func TestRedeem_Gates(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set func(*Extra)
		err error
	}{
		"paused":       {func(e *Extra) { e.Redeem.Paused = true }, ErrWithdrawalsPaused},
		"sender gate":  {func(e *Extra) { e.SenderGated = true }, ErrSenderGated},
		"max amount":   {func(e *Extra) { e.Redeem.MaxAmount = u("1000000") }, ErrMaxWithdrawal},
		"deposit only": {func(e *Extra) { e.Redeem = nil }, ErrInvalidSwapPath},
	} {
		e := sentExtra()
		tc.set(&e)
		_, err := redeem(newSim(t, e), "1000000000")
		assert.ErrorIs(t, err, tc.err, name)
	}
}
