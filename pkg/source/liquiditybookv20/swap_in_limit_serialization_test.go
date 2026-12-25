package liquiditybookv20_test

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/liquiditybookv20"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Swap-in limits are not serialized: a decoded simulator walks the bins for every quote and must quote the same as
// the one it came from, which has its limits.
func TestSwapInLimitAfterMsgpackRoundTrip(t *testing.T) {
	extra, err := json.Marshal(map[string]any{
		"rpcBlockTimestamp": 1705345186,
		"feeParameters": map[string]any{"binStep": 20, "baseFactor": 20000, "filterPeriod": 10, "decayPeriod": 120,
			"reductionFactor": 5000, "variableFeeControl": 2000000, "protocolShare": 1000,
			"maxVolatilityAccumulated": 100000, "indexRef": 8388608, "time": 1705344799},
		"activeBinId": 8388608,
		"bins": []map[string]any{
			{"id": 8388606, "reserveX": 0, "reserveY": 3_000_000},
			{"id": 8388607, "reserveX": 0, "reserveY": 2_000_000},
			{"id": 8388608, "reserveX": 1_000_000, "reserveY": 1_000_000},
			{"id": 8388609, "reserveX": 2_000_000, "reserveY": 0},
			{"id": 8388611, "reserveX": 4_000_000, "reserveY": 0},
		},
	})
	require.NoError(t, err)
	p := entity.Pool{
		Address:  "0x1111111111111111111111111111111111111111",
		Exchange: "traderjoe-v20",
		Type:     liquiditybookv20.DexTypeLiquidityBookV20,
		Reserves: entity.PoolReserves{"7000000", "6000000"},
		Tokens:   []*entity.PoolToken{{Address: "0xa", Swappable: true}, {Address: "0xb", Swappable: true}},
		Extra:    string(extra),
	}
	sim, err := liquiditybookv20.NewPoolSimulator(p)
	require.NoError(t, err)

	quote := func(s pool.IPoolSim, in, out string, amount int64) (*testutil.CalcAmountOutResult, error) {
		return testutil.QuoteOut(testutil.LegacySim{IPoolSim: s}, testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: in, Amount: big.NewInt(amount)}, TokenOut: out})
	}
	for _, pair := range [][2]string{{"0xa", "0xb"}, {"0xb", "0xa"}} {
		_, err := quote(sim, pair[0], pair[1], 1e12)
		require.ErrorIs(t, err, liquiditybookv20.ErrNotFoundBinID)
	}

	encoded, err := msgpack.EncodePoolSimsMap(map[string]pool.IPoolSim{p.Address: sim})
	require.NoError(t, err)
	sims, err := msgpack.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	decoded := sims[p.Address]

	for _, pair := range [][2]string{{"0xa", "0xb"}, {"0xb", "0xa"}} {
		for _, amount := range []int64{1, 1_000, 500_000, 2_000_000, 5_000_000, 9_000_000, 1e12} {
			want, wantErr := quote(sim, pair[0], pair[1], amount)
			got, gotErr := quote(decoded, pair[0], pair[1], amount)
			require.Equal(t, wantErr, gotErr, "%v, %d", pair, amount)
			if wantErr == nil {
				require.Zero(t, want.TokenAmountOut.Amount.Cmp(got.TokenAmountOut.Amount), "%v, %d", pair, amount)
				require.Equal(t, want.SwapInfo, got.SwapInfo, "%v, %d", pair, amount)
			}
		}
	}
}
