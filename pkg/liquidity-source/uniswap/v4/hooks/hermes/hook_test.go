package hermes_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/hermes"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const token0, token1 = "0x1111111111111111111111111111111111111111", "0x2222222222222222222222222222222222222222"

// noMarginPool is a listed pool with no safety margin, so quotes compare to the chain's own numbers.
const noMarginPool = "0x22a6a4e22b3f193a51ac1ab70b052124584d79d0bee0e704db9c080ac0225497"

// Two live sister pools on Elysium (fork at block ~29.35M) with their main pools. In each, a capture
// trades oneForZero, so it takes price from a oneForZero swap and helps a zeroForOne one.
var pools = map[string]struct {
	sqrtP, liq, mainSqrtP, mainLiq string
	tick                           int
	quoteIs0                       bool
}{
	"native quote": {"0x2d625e87d8a79a7bd5cf66bda6c", "0x2b790bfa2a03fbd92", "0x2e1c19a7b42059fd63569257893",
		"0x2c70319237118c246894", 131761, true},
	"erc20 quote": {"0x106380e3b39e4d6079b7823a", "0x1e942e7b9b0dca50b65", "0x10b1ccf2a58746ae52521da4",
		"0x39ea240d65673c4fc6b9b", -54975, false},
}

func u(hex string) uint256.Int { return *uint256.MustFromHex(hex) }

// newSim builds a sister pool; tracked false leaves out the hook state, lower/upper bound its position.
func newSim(t *testing.T, name string, tracked bool, age time.Duration, lower, upper int) pool.IPoolSim {
	return newSimAt(t, noMarginPool, name, tracked, age, lower, upper)
}

func newSimAt(t *testing.T, address, name string, tracked bool, age time.Duration,
	lower, upper int) pool.IPoolSim {
	p := pools[name]
	liq, sqrtP := u(p.liq), u(p.sqrtP)
	hookExtra := ""
	if tracked {
		state := map[string]any{"q0": p.quoteIs0,
			"s": map[string]any{"p": sqrtP.Dec(), "l": liq.Dec(), "f": 3000},
			"m": map[string]any{"p": ptr(u(p.mainSqrtP)).Dec(), "l": ptr(u(p.mainLiq)).Dec(), "f": 1000}}
		raw, err := json.Marshal(state)
		require.NoError(t, err)
		hookExtra = `,"hX":` + string(raw)
	}
	extra := fmt.Sprintf(`{"liquidity":%[1]s,"sqrtPriceX96":%[2]s,"tickSpacing":60,"tick":%[3]d,"lv":%[4]d,`+
		`"ticks":[{"index":%[5]d,"liquidityGross":%[1]s,"liquidityNet":%[1]s},`+
		`{"index":%[6]d,"liquidityGross":%[1]s,"liquidityNet":-%[1]s}]%[7]s}`,
		liq.Dec(), sqrtP.Dec(), p.tick, time.Now().Add(-age).Unix(), lower, upper, hookExtra)
	sim, err := pool.FactoryPoolSim(uniswapv4.DexType)(pool.FactoryParams{
		EntityPool: entity.Pool{Address: address, Type: uniswapv4.DexType, Exchange: "uniswap-v4", SwapFee: 3000,
			Tokens:      []*entity.PoolToken{{Address: token0, Swappable: true}, {Address: token1, Swappable: true}},
			Reserves:    entity.PoolReserves{strings.Repeat("9", 40), strings.Repeat("9", 40)},
			StaticExtra: `{"fee":3000,"tS":60,"hooks":"` + hermes.HookAddresses[0].Hex() + `"}`, Extra: extra},
		ChainID: valueobject.ChainIDElysium, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	return sim
}

func ptr[T any](v T) *T { return &v }

func quote(sim pool.IPoolSim, zeroForOne bool, amountIn string) (*pool.CalcAmtOutResult, error) {
	in, out := token0, token1
	if !zeroForOne {
		in, out = token1, token0
	}
	return sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: in, Amount: *uint256.MustFromDecimal(amountIn)}, TokenOut: out})
}

// The quotes must not exceed what the deployed hook pays, and must stay within its rounding of it.
// Without the capture model the pool quotes 1.7%-3% more than the chain pays on these swaps.
func TestCapturedSwapMatchesChain(t *testing.T) {
	for _, c := range []struct{ name, in, onchain string }{
		{"native quote", "363951015378628705", "671190907815"},
		{"native quote", "363951015378628705604", "664653091482538"},
		{"native quote", "3639510153786287056041", "6110329106295943"},
		{"erc20 quote", "5777830336170162", "1364570208803021222"},
		{"erc20 quote", "5777830336170162211", "1351308933624118300718"},
		{"erc20 quote", "57778303361701622119", "12425234339421948511998"},
	} {
		t.Run(c.name+" "+c.in, func(t *testing.T) {
			res, err := quote(newSim(t, c.name, true, 0, -887220, 887220), false, c.in)
			require.NoError(t, err)
			got, chain := res.TokenAmountOut.Amount, uint256.MustFromDecimal(c.onchain)
			require.False(t, got.Gt(chain), "overquote: %s > %s", got.Dec(), c.onchain)
			var diff uint256.Int
			diff.Sub(chain, &got)
			assert.False(t, diff.Gt(diff.Clone().Rsh(chain, 28)), "too low: %s vs %s", got.Dec(), c.onchain)

			// exact-out must ask for at least what this input pays
			back, err := newSim(t, c.name, true, 0, -887220, 887220).(pool.ICalcAmtIn).CalcAmtIn(
				pool.CalcAmtInParams{TokenAmountOut: *res.TokenAmountOut, TokenIn: token1})
			require.NoError(t, err)
			want := uint256.MustFromDecimal(c.in)
			var slack uint256.Int
			slack.Rsh(want, 28)
			assert.False(t, back.TokenAmountIn.Amount.Lt(slack.Sub(want, &slack)), "exact-out input too low")
		})
	}
}

// The quote has to survive the main pool moving before execution, so it is cut by the pool's margin,
// with and without a capture, and exact-out asks for enough input to still deliver after the cut.
func TestMargin(t *testing.T) {
	for _, c := range []struct {
		address string
		bps     uint64
	}{
		{"0x0b166a272087235104aee75794451620ecd88afbfeca60c5c82694654cf56c45", 151},
		{"0x01", 45}, // not listed
	} {
		for _, zeroForOne := range []bool{true, false} { // favourable, captured against
			in := map[bool]string{true: "690227963461231", false: "363951015378628705604"}[zeroForOne]
			plain, err := quote(newSim(t, "native quote", true, 0, -887220, 887220), zeroForOne, in)
			require.NoError(t, err)
			sim := newSimAt(t, c.address, "native quote", true, 0, -887220, 887220)
			res, err := quote(sim, zeroForOne, in)
			require.NoError(t, err)

			var want uint256.Int
			want.Mul(&plain.TokenAmountOut.Amount, uint256.NewInt(10_000-c.bps))
			want.Div(&want, uint256.NewInt(10_000))
			assert.Equal(t, want.Dec(), res.TokenAmountOut.Amount.Dec())

			tokenIn := map[bool]string{true: token0, false: token1}[zeroForOne]
			back, err := sim.(pool.ICalcAmtIn).CalcAmtIn(
				pool.CalcAmtInParams{TokenAmountOut: *res.TokenAmountOut, TokenIn: tokenIn})
			require.NoError(t, err)
			again, err := quote(sim, zeroForOne, back.TokenAmountIn.Amount.Dec())
			require.NoError(t, err)
			var slack uint256.Int
			slack.Sub(&res.TokenAmountOut.Amount, slack.Rsh(&res.TokenAmountOut.Amount, 28))
			assert.False(t, again.TokenAmountOut.Amount.Lt(&slack), "exact-out input delivers too little")
		}
	}
}

// A capture in the user's favour is not priced: the quote is the plain pool's, below the chain's.
func TestFavourableCaptureIsNotCredited(t *testing.T) {
	res, err := quote(newSim(t, "native quote", true, 0, -887220, 887220), true, "690227963461231")
	require.NoError(t, err)
	assert.Equal(t, "359277168957981160646", res.TokenAmountOut.Amount.Dec()) // chain: 368309706571879482227
}

func TestRejects(t *testing.T) {
	const in = "363951015378628705604"
	_, err := quote(newSim(t, "native quote", false, 0, -887220, 887220), false, in)
	assert.ErrorContains(t, err, hermes.ErrNotTracked.Error())
	_, err = quote(newSim(t, "native quote", true, 2*time.Minute, -887220, 887220), false, in)
	assert.ErrorContains(t, err, hermes.ErrStale.Error())
	// the capture ends near tick 132000, past a position that stops at 131820
	_, err = quote(newSim(t, "native quote", true, 0, -887220, 131820), false, in)
	assert.ErrorContains(t, err, hermes.ErrAcrossTicks.Error())
}

// The afterSwap capture only runs if profitable, which the main pool's own hook decides, so a route
// must not swap here twice.
func TestSingleSwapPerRoute(t *testing.T) {
	sim := newSim(t, "native quote", true, 0, -887220, 887220)
	assert.Equal(t, string(valueobject.ExchangeUniswapV4Hermes), sim.GetExchange())
	assert.True(t, valueobject.IsSingleSwapSource(sim.GetExchange()))
}
