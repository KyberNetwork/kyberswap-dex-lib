package velodromev2_test

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	velodromev2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velodrome-v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// A simulator sent through msgpack, as the router receives it, prices the tax as before: the tax
// handler is part of its serialized state.
func TestTaxAfterMsgpackRoundTrip(t *testing.T) {
	t.Parallel()
	const weth, degen = "0x4200000000000000000000000000000000000006", "0xde5ed76e7c05ec5e4572cfc88d1acea165109e44"
	p := entity.Pool{Address: "0x9e4cb8b916289864321661ce02cf66aa5ba63c94", Exchange: "aerodrome",
		Type:     velodromev2.DexType,
		Reserves: entity.PoolReserves{"166579067762010917945", "30215077318001718108921"},
		Tokens:   []*entity.PoolToken{{Address: weth, Swappable: true}, {Address: degen, Swappable: true}},
		StaticExtra: `{"feePrecision":10000,"decimal0":"1000000000000000000","decimal1":"1000000000000000000",` +
			`"stable":false}`,
		Extra: `{"isPaused":false,"fee":100,"tT":{"token":"` + degen +
			`","buyTax":"100","sellTax":"300","pv":2}}`,
	}
	sim, err := velodromev2.NewPoolSimulator(p)
	require.NoError(t, err)
	encoded, err := msgpack.EncodePoolSimsMap(map[string]pool.IPoolSim{p.Address: sim})
	require.NoError(t, err)
	sims, err := msgpack.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	decoded := sims[p.Address]

	untaxed := p
	untaxed.Extra = `{"isPaused":false,"fee":100}`
	plainSim, err := velodromev2.NewPoolSimulator(untaxed)
	require.NoError(t, err)

	for _, in := range []pool.TokenAmount{{Token: degen, Amount: big.NewInt(1e18)}, {Token: weth, Amount: big.NewInt(1e16)}} {
		out := map[string]string{weth: degen, degen: weth}[in.Token]
		param := testutil.CalcAmountOutParams{TokenAmountIn: in, TokenOut: out}
		want, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(param)
		require.NoError(t, err)
		got, err := testutil.QuoteOut(decoded, param)
		require.NoError(t, err)
		assert.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount, in.Token)
		plain, err := testutil.LegacySim{IPoolSim: plainSim}.CalcAmountOut(param)
		require.NoError(t, err)
		assert.Equal(t, -1, got.TokenAmountOut.Amount.Cmp(plain.TokenAmountOut.Amount), "%s: still taxed", in.Token)
	}
}
