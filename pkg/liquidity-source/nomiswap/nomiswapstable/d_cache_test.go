package nomiswapstable

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The D cached at construction quotes the same as solving it per quote, also once UpdateBalance has dropped it.
func TestDCacheMatchesSolving(t *testing.T) {
	t.Parallel()
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(`{"address": "0xpool", "exchange": "nomiswap", "type": "nomiswap-stable", "reserves": ["53332989360391363843011", "74994257625190868514451"], "tokens": [{"address": "0x55d398326f99059fF775485246999027B3197955", "swappable": true}, {"address": "0x8AC76a51cc950d9822D68b83fE1Ad97B32Cd580d", "swappable": true}], "extra": "{\"swapFee\":6,\"token0PrecisionMultiplier\":1,\"token1PrecisionMultiplier\":1,\"a\":200000}"}`), &p))
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	tokens := sim.Info.Tokens
	same := func() {
		plain := *sim
		plain.dCache = nil
		for _, pair := range [][2]string{{tokens[0], tokens[1]}, {tokens[1], tokens[0]}} {
			for amount := big.NewInt(1); amount.BitLen() < 90; amount.Mul(amount, big.NewInt(7)) {
				param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: pair[0],
					Amount: new(big.Int).Set(amount)}, TokenOut: pair[1]}
				want, wantErr := calc(&plain, param)
				got, gotErr := calc(sim, param)
				require.Equal(t, wantErr, gotErr)
				require.Equal(t, want, got)
			}
		}
	}
	same()
	updated := false
	for amount := int64(1e18); amount > 1 && !updated; amount /= 10 {
		param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: tokens[0],
			Amount: big.NewInt(amount)}, TokenOut: tokens[1]}
		if res, err := calc(sim, param); err == nil {
			sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: param.TokenAmountIn,
				TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
			updated = true
		}
	}
	require.True(t, updated)
	same()
}

func calc(sim *PoolSimulator, param pool.CalcAmountOutParams) (res *pool.CalcAmountOutResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			res, err = nil, errPanic
		}
	}()
	return sim.CalcAmountOut(param)
}

var errPanic = errorString("panicked")

type errorString string

func (e errorString) Error() string { return string(e) }
