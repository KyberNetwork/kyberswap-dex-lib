package unipoolv3_test

import (
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	unipoolv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// A simulator and the one a swap left come back whole from pkg/msgpack, which the router receives them through.
func TestPoolSimulator_Msgpack(t *testing.T) {
	t.Parallel()
	raw, err := os.Open("testdata/swaps.jsonl")
	require.NoError(t, err)
	defer func() { _ = raw.Close() }()
	var c struct{ Pool entity.Pool }
	require.NoError(t, json.NewDecoder(raw).Decode(&c))
	var extra unipoolv3.Extra
	require.NoError(t, json.Unmarshal([]byte(c.Pool.Extra), &extra))
	extra.TokenGasSkew = &[2][2]int64{{4_725, -3_775}, {8_709, -2_091}}
	tracked, err := json.Marshal(extra)
	require.NoError(t, err)
	c.Pool.Extra = string(tracked)
	sim, err := unipoolv3.NewPoolSimulator(c.Pool)
	require.NoError(t, err)

	swapped := sim.CloneState()
	in := pool.TokenAmount{Token: c.Pool.Tokens[0].Address, Amount: new(big.Int).Rsh(sim.GetReserves()[0].ToBig(), 12)}
	res, err := testutil.QuoteOut(testutil.LegacySim{IPoolSim: swapped}, testutil.CalcAmountOutParams{TokenAmountIn: in, TokenOut: c.Pool.Tokens[1].Address})
	require.NoError(t, err)
	testutil.LegacySim{IPoolSim: swapped}.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})

	want := map[string]pool.IPoolSim{"read": sim, "swapped": swapped}
	encoded, err := msgpack.EncodePoolSimsMap(want)
	require.NoError(t, err)
	got, err := msgpack.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	require.Equal(t, want, got)
}
