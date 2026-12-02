package metricpropamm

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"testing"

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
		sim := func() *PoolSimulator {
			s := lo.Must(NewPoolSimulator(ep))
			s.noStaleCheck = true
			return s
		}()
		tokens := sim.GetTokens()
		for dir := range 2 {
			tokenIn, tokenOut := tokens[dir], tokens[1-dir]
			for i, amount := range equivAmounts(sim.GetReserves()[dir]) {
				param := pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amount}, TokenOut: tokenOut}
				res, err := safeQuote(sim.CloneState(), param)
				line := fmt.Sprintf("%s %d %d", ep.Address, dir, i)
				if err != nil {
					lines = append(lines, fmt.Sprintf("%s: %v", line, err))
					continue
				}
				lines = append(lines, fmt.Sprintf("%s: %s %s %s %d %s", line, equivAmount(res.TokenAmountOut),
					equivAmount(res.Fee), equivAmount(res.RemainingTokenAmountIn), res.Gas, "-"))

				clone := sim.CloneState()
				clone.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: param.TokenAmountIn,
					TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
				for _, next := range []int{dir, 1 - dir} {
					nextAmount := new(big.Int).Div(sim.GetReserves()[next], big.NewInt(1000))
					after, err := safeQuote(clone, pool.CalcAmountOutParams{
						TokenAmountIn: pool.TokenAmount{Token: tokens[next], Amount: nextAmount},
						TokenOut:      tokens[1-next]})
					if err != nil {
						lines = append(lines, fmt.Sprintf("%s after %d: %v", line, next, err))
					} else {
						lines = append(lines, fmt.Sprintf("%s after %d: %s %d", line, next,
							equivAmount(after.TokenAmountOut), after.Gas))
					}
				}

				again, err := safeQuote(sim, param)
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
	lines := quoteEquivLines(t)
	require.Greater(t, len(lines), 400)
	h := sha256.New()
	for _, line := range lines {
		h.Write([]byte(line + "\n"))
	}
	require.Equal(t, "22767eb555e8aa66bd43a00570a9e505294d4f3f45d07467cc17c1ec8aa321a1", hex.EncodeToString(h.Sum(nil)))
}

// TestCloneStateSharesBins pins CloneState to the simulator and its reserves slice, whatever the
// number of bins, and checks UpdateBalance on the clone leaves the original's bins and reserves.
func TestCloneStateSharesBins(t *testing.T) {
	for _, ep := range ethereumFixturePools(t) {
		sim := lo.Must(NewPoolSimulator(ep))
		sim.noStaleCheck = true
		require.NotEmpty(t, sim.extra.Bids)
		require.Equal(t, 2.0, testing.AllocsPerRun(20, func() { cloneSink = sim.CloneState() }), ep.Address)

		bids, initBid := fmt.Sprint(sim.extra.Bids), sim.extra.InitBid.String()
		reserves := fmt.Sprint(sim.Info.Reserves)
		tokens := sim.GetTokens()
		amountIn := new(big.Int).Div(sim.Info.Reserves[0], big.NewInt(100))
		res, err := safeQuote(sim, pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tokens[0], Amount: amountIn}, TokenOut: tokens[1]})
		if err != nil {
			continue
		}
		clone := sim.CloneState()
		clone.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: tokens[0],
			Amount: amountIn}, TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee})
		require.Equal(t, bids, fmt.Sprint(sim.extra.Bids), ep.Address)
		require.Equal(t, initBid, sim.extra.InitBid.String(), ep.Address)
		require.Equal(t, reserves, fmt.Sprint(sim.Info.Reserves), ep.Address)
	}
}

// safeQuote is CalcAmountOut with a panic turned into an error. Some captured states panic in the
// legacy rate (a division by zero); the grid records that as it records an error.
func safeQuote(sim pool.IPoolSimulator, param pool.CalcAmountOutParams) (res *pool.CalcAmountOutResult,
	err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, fmt.Errorf("panic: %v", r)
		}
	}()
	return sim.CalcAmountOut(param)
}

// cloneSink keeps CloneState results alive so the allocation tests measure them.
var cloneSink pool.IPoolSimulator
