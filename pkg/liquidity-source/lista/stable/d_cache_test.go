package stable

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
	require.NoError(t, json.Unmarshal([]byte(`{
		"address":"0xd46bfa2b03a8467d3fe1685d8d79eb195cb19675",
		"exchange":"lista-stable",
		"type":"lista-stable",
		"reserves":["101194664603798614406","101194664","202389327724267031814"],
		"tokens":[
			{"address":"0x8d0d000ee44948fc98c9b98a4fa4921476f08b0d","symbol":"USD1","decimals":18,"swappable":true},
			{"address":"0xdac17f958d2ee523a2206206994597c13d831ec7","symbol":"USDT","decimals":6,"swappable":true}
		],
		"extra":"{\"initialA\":\"500000\",\"futureA\":\"500000\",\"initialATime\":0,\"futureATime\":0,\"swapFee\":\"1000000\",\"adminFee\":\"2000000000\",\"oraclePrices\":[999360000000000000,999360000000000000],\"priceDiffThreshold\":[50000000000000000,50000000000000000]}",
		"staticExtra":"{\"lpToken\":\"0xA7ABa0A4603d274D2536AE21cF6AbE7aa7293d9e\",\"aPrecision\":\"100\",\"precisionMultipliers\":[\"1\",\"1000000000000\"],\"rates\":[\"1000000000000000000\",\"1000000000000000000000000000000\"],\"isNativeCoins\":[false,false]}"
	}`), &p))
	sim, err := NewPoolSimulator(p)
	require.NoError(t, err)
	tokens := sim.Info.Tokens
	same := func() {
		plain := *sim
		plain.dCache = dCache{}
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
