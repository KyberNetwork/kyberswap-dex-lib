package stableng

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

const equivPool = `{"address":"0x3adf984c937fa6846e5a24e0a68521bdaf767ce1","exchange":"curve-stable-ng","type":"curve-stable-ng","timestamp":1709287180,"reserves":["8994725349517509957774712","1568153728639","10550045569550900254909685"],"tokens":[{"address":"0x498bf2b1e120fed3ad3d42ea2165e9b73f99c1e5","symbol":"crvUSD","decimals":18,"swappable":true},{"address":"0xff970a61a04b1ca14834a43f5de4533ebddb5cc8","symbol":"USDC.e","decimals":6,"swappable":true}],"extra":"{\"InitialA\":\"100000\",\"FutureA\":\"100000\",\"InitialATime\":0,\"FutureATime\":0,\"SwapFee\":\"1000000\",\"AdminFee\":\"5000000000\",\"OffpegFeeMultiplier\":\"50000000000\",\"RateMultipliers\":[\"1000000000000000000\",\"1000000000000000000000000000000\"]}","staticExtra":"{\"APrecision\":\"100\"}","blockNumber":185977087}`

// CalcAmountOut builds its result in one backing struct instead of separate allocations for the result, its
// TokenAmounts and their big.Ints. Results and UpdateBalance chains must match the separate allocations exactly:
// the digest comes from them (418511fbc).
func TestQuoteBackingMatchesSeparateAllocations(t *testing.T) {
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(equivPool), &ep))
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
	require.Equal(t, "775f1d22cb9e7fcdd8cdc533f251dc5fed9aeebf31fae26db5d430e0bbf5c66f", fmt.Sprintf("%x", h.Sum(nil)))
}
