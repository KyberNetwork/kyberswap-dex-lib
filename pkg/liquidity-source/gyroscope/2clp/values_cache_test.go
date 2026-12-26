package gyro2clp

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The invariant and virtual parameters cached at construction quotes the same as solving it per quote, also once UpdateBalance has dropped it.
func TestValuesCacheMatchesSolving(t *testing.T) {
	t.Parallel()
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(`{"address":"0xdac42eeb17758daa38caf9a3540c808247527ae3","exchange":"gyroscope-2clp","type":"gyroscope-2clp","timestamp":1702978154,"reserves":["41488841728","42841512988282624073636"],"tokens":[{"address":"0x2791bca1f2de4661ed88a30c99a7a9449aa84174","weight":1,"swappable":true},{"address":"0x8f3cf7ad23cd3cadbd9735aff958023239c6a063","weight":1,"swappable":true}],"extra":"{\"swapFeePercentage\":\"0xb5e620f48000\",\"paused\":false}","staticExtra":"{\"poolId\":\"0xdac42eeb17758daa38caf9a3540c808247527ae3000200000000000000000a2b\",\"poolType\":\"Gyro2\",\"poolTypeVersion\":0,\"scalingFactors\":[\"0xc9f2c9cd04674edea40000000\",\"0xde0b6b3a7640000\"],\"sqrtParameters\":[\"0xdd7d21d9fd0cd67\",\"0xde9959a7b067d3c\"],\"vault\":\"0xba12222222228d8ba445958a75a0704d566bf2c8\"}","blockNumber":51305088}`), &p))
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	tokens := sim.Info.Tokens
	same := func() {
		plain := *sim
		plain.values = nil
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
