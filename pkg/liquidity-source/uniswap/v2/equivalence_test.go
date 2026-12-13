package uniswapv2

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"math/rand/v2"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// CalcAmountOut builds its result in one backing struct instead of separate allocations for the result, its
// TokenAmounts and their big.Ints. Results and UpdateBalance chains must match the separate allocations exactly:
// the digest comes from them (418511fbc).
func TestQuoteBackingMatchesSeparateAllocations(t *testing.T) {
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolEncoded), &ep))
	cur, err := NewPoolSimulator(ep)
	require.NoError(t, err)

	r := rand.New(rand.NewPCG(7, 1))
	h := sha256.New()
	applied := 0
	n := len(cur.Info.Tokens)
	for range 300 {
		in := r.IntN(n)
		out := (in + 1 + r.IntN(n-1)) % n
		tIn, tOut := cur.Info.Tokens[in], cur.Info.Tokens[out]
		amt := new(big.Int).Div(cur.Info.Reserves[in], big.NewInt(int64(1)<<r.IntN(24)+1))
		res, err := cur.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: amt}, TokenOut: tOut})
		if err != nil {
			_, _ = fmt.Fprintf(h, "%s err %v\n", amt, err)
			continue
		}
		_, _ = fmt.Fprintf(h, "%s %s %s %s %s %d %v\n", amt, res.TokenAmountOut.Token, res.TokenAmountOut.Amount,
			res.Fee.Token, res.Fee.Amount, res.Gas, res.SwapInfo)
		next := cur.CloneState().(*PoolSimulator)
		next.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: tIn, Amount: amt},
			TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
		applied++
		cur = next
	}
	_, _ = fmt.Fprintf(h, "end %v\n", cur.Info.Reserves)
	t.Logf("applied %d", applied)
	require.Greater(t, applied, 100, "too few quotes succeeded to cover the result path")
	require.Equal(t, "625b340714408a0346a342294b047dedef37df77ec962b0c21f000a29e65ae12", fmt.Sprintf("%x", h.Sum(nil)))
}
