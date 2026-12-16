package msgpack

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	v4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/deli"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// The gauges of a DeliHook pool must survive the msgpack cache, also when absent.
func TestDeliHookGaugesRoundTrip(t *testing.T) {
	for name, c := range map[string]struct {
		hookExtra string
		limited   bool
	}{
		"gauges":    {`,"hX":{"g":[{"l":0,"t":0,"k":[{"i":-60,"n":1},{"i":60,"n":-1}]}]}`, true},
		"no gauges": {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			sim, err := v4.NewPoolSimulator(entity.Pool{
				Address: "0x1111111111111111111111111111111111111111111111111111111111111111", Type: v4.DexType, SwapFee: 3000,
				Reserves: []string{"1000000000000", "1000000000000"},
				Tokens: []*entity.PoolToken{
					{Address: "0x4e74d4db6c0726ccded4656d0bce448876bb4c7a", Decimals: 18, Swappable: true},
					{Address: "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913", Decimals: 6, Swappable: true},
				},
				Extra: `{"liquidity":1000000000000,"sqrtPriceX96":79228162514264337593543950336,"tickSpacing":60,"tick":0,` +
					`"ticks":[{"index":-887220,"liquidityGross":1000000000000,"liquidityNet":1000000000000},` +
					`{"index":887220,"liquidityGross":1000000000000,"liquidityNet":-1000000000000}]` + c.hookExtra + `}`,
				StaticExtra: `{"0x0":[false,false],"fee":8388608,"tS":60,"hooks":"0x570a48f96035c2874de1c0f13c5075a05683b0cc"}`,
			}, valueobject.ChainIDBase)
			require.NoError(t, err)

			encoded, err := EncodePoolSimsMap(map[string]pool.IPoolSim{sim.GetAddress(): sim})
			require.NoError(t, err)
			decoded, err := DecodePoolSimsMap(encoded)
			require.NoError(t, err)

			for _, s := range []pool.IPoolSim{sim, decoded[sim.GetAddress()]} {
				for in := range 2 {
					tokens := sim.Info.Tokens
					quote := func(amount uint64) error {
						_, err := s.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{
							Token: tokens[in], Amount: *uint256.NewInt(amount)}, TokenOut: tokens[1-in]})
						return err
					}
					require.NoError(t, quote(1_000_000))
					if c.limited {
						require.ErrorIs(t, quote(10_000_000_000), deli.ErrGaugeLiquidity)
					} else {
						require.NoError(t, quote(10_000_000_000))
					}
				}
			}
		})
	}
}

// A constant-product pool must quote the same from the msgpack cache, in both directions.
func TestDeliConstantProductHookRoundTrip(t *testing.T) {
	sim, err := v4.NewPoolSimulator(entity.Pool{
		Address: "0x1111111111111111111111111111111111111111111111111111111111111111", Type: v4.DexType, SwapFee: 3000,
		Reserves: []string{"1000000000000", "3000000000000"},
		Tokens: []*entity.PoolToken{
			{Address: "0x4e74d4db6c0726ccded4656d0bce448876bb4c7a", Decimals: 18, Swappable: true},
			{Address: "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913", Decimals: 6, Swappable: true},
		},
		Extra:       `{"liquidity":0,"sqrtPriceX96":79228162514264337593543950336,"tickSpacing":1,"tick":0,"ticks":[]}`,
		StaticExtra: `{"0x0":[false,false],"fee":3000,"tS":1,"hooks":"0x95afbc0fccf974b41380f24e562f15b6dd90fac8"}`,
	}, valueobject.ChainIDBase)
	require.NoError(t, err)
	encoded, err := EncodePoolSimsMap(map[string]pool.IPoolSim{sim.GetAddress(): sim})
	require.NoError(t, err)
	decoded, err := DecodePoolSimsMap(encoded)
	require.NoError(t, err)

	tokens := sim.Info.Tokens
	for first := range 2 {
		var got [2]string
		for i, base := range []pool.IPoolSim{sim, decoded[sim.GetAddress()]} {
			s, amount := base.CloneState(), *uint256.NewInt(5_000_000_000)
			for hop := range 2 { // the second swap reads the reserves the first one's wBLT fee left
				in := pool.TokenAmt{Token: tokens[(first+hop)%2], Amount: amount}
				r, err := s.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: tokens[(first+hop+1)%2]})
				require.NoError(t, err)
				amount = r.TokenAmountOut.Amount
				s.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *r.TokenAmountOut,
					SwapInfo: r.SwapInfo})
			}
			got[i] = amount.Dec()
		}
		require.Equal(t, got[0], got[1])
	}
}
