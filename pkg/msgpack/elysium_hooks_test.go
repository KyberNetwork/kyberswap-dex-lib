package msgpack

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	v4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/hermes"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/poseidon"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/troymintprop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// The Elysium hooks must survive the msgpack pool cache with their state.
func TestElysiumHooksRoundTrip(t *testing.T) {
	for name, addr := range map[string]common.Address{
		"hermes":       hermes.HookAddresses[0],
		"poseidon":     poseidon.HookAddresses[0],
		"troymintprop": troymintprop.HookAddresses[0],
	} {
		t.Run(name, func(t *testing.T) {
			static, err := json.Marshal(map[string]any{"0x0": [2]bool{}, "fee": 3000, "tS": 60, "hooks": addr})
			require.NoError(t, err)
			sim, err := v4.NewPoolSimulator(entity.Pool{Address: "0x11", Type: v4.DexType, SwapFee: 3000,
				Reserves: []string{"1000000000000", "1000000000000"}, StaticExtra: string(static),
				Extra: `{"liquidity":1000000000000,"sqrtPriceX96":79228162514264337593543950336,"tickSpacing":60,` +
					`"tick":0,"ticks":[{"index":-887220,"liquidityGross":1000000000000,"liquidityNet":1000000000000},` +
					`{"index":887220,"liquidityGross":1000000000000,"liquidityNet":-1000000000000}]}`,
				Tokens: []*entity.PoolToken{{Address: "0xe0", Swappable: true}, {Address: "0xf0", Swappable: true}}},
				valueobject.ChainIDElysium)
			require.NoError(t, err)
			encoded, err := EncodePoolSimsMap(map[string]pool.IPoolSim{"a": sim})
			require.NoError(t, err)
			decoded, err := DecodePoolSimsMap(encoded)
			require.NoError(t, err)
			require.Equal(t, sim.GetExchange(), decoded["a"].GetExchange())
		})
	}
}
