package uniswapv3

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"math/rand/v2"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// A quote's result moved its remaining-input big.Int out of the one-allocation backing struct. Results, the
// partial fills a price limit causes, and UpdateBalance chains must match the previous layout exactly: the digest
// comes from it (418511fbc).
func TestQuoteBackingMatchesPreviousLayout(t *testing.T) {
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolEncoded), &ep))
	cur, err := NewPoolSimulator(ep, valueobject.ChainIDEthereum)
	require.NoError(t, err)

	r := rand.New(rand.NewPCG(7, 1))
	h := sha256.New()
	partial := 0
	for range 300 {
		in := r.IntN(2)
		tIn, tOut := cur.Info.Tokens[in], cur.Info.Tokens[1-in]
		amt := new(big.Int).Div(cur.Info.Reserves[in], big.NewInt(int64(1)<<r.IntN(24)+1))
		var limit uint256.Int // zero: no limit; else a limit close to the price so the fill is partial
		if r.IntN(2) == 0 {
			limit.Set(&cur.V3Pool.SqrtRatioX96)
			bps := uint256.NewInt(uint64(r.IntN(50) + 1))
			step := new(uint256.Int).Mul(&limit, bps)
			step.Div(step, uint256.NewInt(10000))
			if in == 0 {
				limit.Sub(&limit, step)
			} else {
				limit.Add(&limit, step)
			}
		}
		res, err := cur.CalcAmountOutWithPriceLimit(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: amt}, TokenOut: tOut}, limit)
		if err != nil {
			_, _ = fmt.Fprintf(h, "%s %s err %v\n", amt, &limit, err)
			continue
		}
		si := res.SwapInfo.(SwapInfo)
		_, _ = fmt.Fprintf(h, "%s %s %s %s/%s %s %d %s %s %s %d\n", amt, &limit, res.TokenAmountOut.Amount,
			res.RemainingTokenAmountIn.Token, res.RemainingTokenAmountIn.Amount, res.Fee.Token, res.Gas,
			si.RemainingAmountIn, si.NextStateSqrtRatioX96, &si.NextStateLiquidity, si.NextStateTickCurrent)
		if res.RemainingTokenAmountIn.Amount.Sign() > 0 {
			partial++
		}
		next := cur.CloneState().(*PoolSimulator)
		used := new(big.Int).Sub(amt, res.RemainingTokenAmountIn.Amount)
		next.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: used},
			TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
		cur = next
	}
	_, _ = fmt.Fprintf(h, "end %s %s %d %v\n", &cur.V3Pool.SqrtRatioX96, &cur.V3Pool.Liquidity, cur.V3Pool.TickCurrent,
		cur.Info.Reserves)
	t.Logf("partial fills %d", partial)
	require.Positive(t, partial, "no quote filled partly: the remaining-input path is not covered")
	require.Equal(t, "f12d11672940f6dd1c8e833fcc75f58fed7d162e584ba0f76064bc42117b40ac", fmt.Sprintf("%x", h.Sum(nil)))
}
