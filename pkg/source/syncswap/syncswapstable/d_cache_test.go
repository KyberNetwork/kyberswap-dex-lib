package syncswapstable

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
	require.NoError(t, json.Unmarshal([]byte(`{"address": "0x92eae0b3a75f3ef6c50369ce8ca96b285d2139b8", "exchange": "syncswap", "type": "syncswap-stable", "reserves": ["276926762767", "284081796016"], "tokens": [{"address": "0x3355df6d4c9c3035724fd0e3914de96a5a83aaf4", "swappable": true}, {"address": "0xfc7e56298657b002b3e656400e746b7212912757", "swappable": true}], "extra": "{\"swapFee0To1\":40,\"swapFee1To0\":40,\"token0PrecisionMultiplier\":1000000000000,\"token1PrecisionMultiplier\":1000000000000}"}`), &p))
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
