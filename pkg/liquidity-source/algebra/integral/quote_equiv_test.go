package integral

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"testing"

	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// ethereumFixturePools loads pool states captured from Ethereum mainnet on 2026-10-24.
func ethereumFixturePools(t testing.TB) []entity.Pool {
	f, err := os.Open("testdata/ethereum_pools_20261024.json.gz")
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	require.NoError(t, err)
	var pools []entity.Pool
	require.NoError(t, json.NewDecoder(zr).Decode(&pools))
	require.NotEmpty(t, pools)
	return pools
}

// equivAmounts is the fuzz grid for one direction: zero, dust, powers of ten and fractions to
// multiples of the input reserve, so quotes stay inside one tick, cross ticks and run past liquidity.
func equivAmounts(reserveIn *big.Int) []*big.Int {
	amounts := []*big.Int{big.NewInt(0), big.NewInt(1), big.NewInt(7)}
	for k := int64(3); k <= 30; k += 3 {
		amounts = append(amounts, new(big.Int).Exp(big.NewInt(10), big.NewInt(k), nil))
	}
	for _, frac := range [][2]int64{{1, 1_000_000}, {1, 1000}, {1, 100}, {1, 10}, {1, 2}, {1, 1}, {2, 1}, {10, 1}} {
		a := new(big.Int).Mul(reserveIn, big.NewInt(frac[0]))
		amounts = append(amounts, a.Div(a, big.NewInt(frac[1])))
	}
	return amounts
}

func equivAmount(ta *pool.TokenAmount) string {
	if ta == nil || ta.Amount == nil {
		return "-"
	}
	return ta.Amount.String()
}

// quoteEquivLines quotes the fixture pools over equivAmounts both ways, applies each quote to a clone
// with UpdateBalance and quotes that clone again both ways, and checks the original quotes the same
// after its clone moved. Every result, error and swap info is rendered, so any change shows.
func quoteEquivLines(t testing.TB) []string {
	var lines []string
	for _, ep := range ethereumFixturePools(t) {
		sim := lo.Must(NewPoolSimulator(ep))
		tokens := sim.GetTokens()
		for dir := range 2 {
			tokenIn, tokenOut := tokens[dir], tokens[1-dir]
			for i, amount := range equivAmounts(sim.GetReserves()[dir]) {
				param := pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amount}, TokenOut: tokenOut}
				res, err := sim.CloneState().CalcAmountOut(param)
				line := fmt.Sprintf("%s %d %d", ep.Address, dir, i)
				if err != nil {
					lines = append(lines, fmt.Sprintf("%s: %v", line, err))
					continue
				}
				lines = append(lines, fmt.Sprintf("%s: %s %s %s %d %s", line, equivAmount(res.TokenAmountOut),
					equivAmount(res.Fee), equivAmount(res.RemainingTokenAmountIn), res.Gas, func() string {
						su := res.SwapInfo.(StateUpdate)
						return fmt.Sprintf("%s %s %d", su.Liquidity.Dec(), su.Price.Dec(), su.Tick)
					}()))

				clone := sim.CloneState()
				clone.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: param.TokenAmountIn,
					TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
				for _, next := range []int{dir, 1 - dir} {
					nextAmount := new(big.Int).Div(sim.GetReserves()[next], big.NewInt(1000))
					after, err := clone.CalcAmountOut(pool.CalcAmountOutParams{
						TokenAmountIn: pool.TokenAmount{Token: tokens[next], Amount: nextAmount},
						TokenOut:      tokens[1-next]})
					if err != nil {
						lines = append(lines, fmt.Sprintf("%s after %d: %v", line, next, err))
					} else {
						lines = append(lines, fmt.Sprintf("%s after %d: %s %d", line, next,
							equivAmount(after.TokenAmountOut), after.Gas))
					}
				}

				again, err := sim.CalcAmountOut(param)
				require.NoError(t, err, line)
				require.Equal(t, equivAmount(res.TokenAmountOut), equivAmount(again.TokenAmountOut),
					"%s: the original moved with its clone", line)
			}
		}
	}
	return lines
}

// TestQuoteEquivalenceEthereumFixtures pins every quote over quoteEquivLines to the digest the code
// gave before the allocation cuts, so they cannot move a quote, an error, a swap info or a
// post-UpdateBalance quote.
func TestQuoteEquivalenceEthereumFixtures(t *testing.T) {
	oldTime := blockTimestamp
	blockTimestamp = func() uint32 { return 1792863000 }
	t.Cleanup(func() { blockTimestamp = oldTime })
	lines := quoteEquivLines(t)
	require.Greater(t, len(lines), 400)
	h := sha256.New()
	for _, line := range lines {
		h.Write([]byte(line + "\n"))
	}
	require.Equal(t, "e8b223158ed373a1f1382ae34751ab61e98884efb3bef485abf128884cafd2e8", hex.EncodeToString(h.Sum(nil)))
}

// TestCalcAmountOutAllocations pins a quote to its result backing and SwapInfo box: the step cache
// and the price limit stay on the stack.
func TestCalcAmountOutAllocations(t *testing.T) {
	for _, ep := range ethereumFixturePools(t) {
		sim := lo.Must(NewPoolSimulator(ep))
		tokens := sim.GetTokens()
		for dir := range 2 {
			param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: tokens[dir],
				Amount: new(big.Int).Div(sim.GetReserves()[dir], big.NewInt(100))}, TokenOut: tokens[1-dir]}
			if _, err := sim.CalcAmountOut(param); err != nil {
				continue
			}
			allocs := testing.AllocsPerRun(20, func() { quoteSink, _ = sim.CalcAmountOut(param) })
			require.LessOrEqual(t, allocs, 2.0, "%s %d", ep.Address, dir)
		}
	}
}

// TestCloneStateOneAllocation pins CloneState to one allocation and checks the clone owns its
// liquidity and price.
func TestCloneStateOneAllocation(t *testing.T) {
	sim := lo.Must(NewPoolSimulator(ethereumFixturePools(t)[0]))
	require.Equal(t, 1.0, testing.AllocsPerRun(20, func() { cloneSink = sim.CloneState() }))

	liquidity, price := sim.liquidity.Clone(), sim.globalState.Price.Clone()
	clone := sim.CloneState().(*PoolSimulator)
	clone.liquidity.AddUint64(clone.liquidity, 1)
	clone.globalState.Price.AddUint64(clone.globalState.Price, 1)
	require.Equal(t, liquidity, sim.liquidity)
	require.Equal(t, price, sim.globalState.Price)
}

// TestMulDivFeeDenominator checks the single-word fast path against MulDivOverflow at its edges.
func TestMulDivFeeDenominator(t *testing.T) {
	max := new(uint256.Int).SetAllOne()
	xs := []*uint256.Int{uint256.NewInt(0), uint256.NewInt(1), uint256.NewInt(999_999), uint256.NewInt(1e18), max}
	for bits := uint(234); bits <= 238; bits++ {
		x := new(uint256.Int).Lsh(uint256.NewInt(1), bits)
		xs = append(xs, x, new(uint256.Int).SubUint64(x, 1), new(uint256.Int).AddUint64(x, 12345))
	}
	for _, x := range xs {
		for _, y := range []uint64{0, 1, 3000, 997_000, 999_999, 1_000_000} {
			yU := uint256.NewInt(y)
			var want, got uint256.Int
			_, wantOverflow := want.MulDivOverflow(x, yU, FEE_DENOMINATOR)
			gotOverflow := mulDivFeeDenominator(&got, x, yU)
			require.Equal(t, wantOverflow, gotOverflow, "%s %d", x.Dec(), y)
			require.Equal(t, want, got, "%s %d", x.Dec(), y)
		}
	}
}

// cloneSink keeps CloneState results alive so the allocation tests measure them.
var cloneSink pool.IPoolSimulator

// quoteSink keeps CalcAmountOut results alive so the allocation tests measure them.
var quoteSink *pool.CalcAmountOutResult
