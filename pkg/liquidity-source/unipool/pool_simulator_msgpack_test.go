package unipool_test

import (
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The router receives simulators through pkg/msgpack (unexported fields): the loan book, the vault records and
// the block time of a route must survive the trip, so that a decoded simulator replays the same liquidations.
func TestMsgpackRoundTrip(t *testing.T) {
	const (
		ev    = "0xe7e7e741c23a4767831a56a8c99f522c5ac1e7e7"
		usdt0 = "0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9"
		weth  = "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"
	)
	for _, tc := range []struct {
		fixture, tokenIn, tokenOut string
		now, chunk                 int64
	}{
		// the swaps liquidate USD₮0 tick 3677, and three ticks in two passes
		{"testdata/arbitrum_ev_usdt0_527135457.json", usdt0, ev, 1795528235, 1_000_000},
		{"testdata/arbitrum_weth_usdt0_fork_cascade.json", usdt0, weth, 1800548069, 1_000_000},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			unipool.PinNow(t, tc.now)
			raw, err := os.ReadFile(tc.fixture)
			require.NoError(t, err)
			var p entity.Pool
			require.NoError(t, json.Unmarshal(raw, &p))
			sim, err := unipool.NewPoolSimulator(p)
			require.NoError(t, err)

			// a first chunk liquidates, then the decoded simulator must see what it left
			params := func(tokenIn, tokenOut string, amount int64) testutil.CalcAmountOutParams {
				return testutil.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: big.NewInt(amount)}, TokenOut: tokenOut}
			}
			roundTrip := func(sim any) testutil.LegacySim {
				enc, err := msgpack.EncodePoolSimsMap(map[string]pool.IPoolSim{"p": sim.(*unipool.PoolSimulator)})
				require.NoError(t, err)
				dec, err := msgpack.DecodePoolSimsMap(enc)
				require.NoError(t, err)
				return testutil.LegacySim{IPoolSim: dec["p"]}
			}
			res, err := sim.CalcAmountOut(params(tc.tokenIn, tc.tokenOut, tc.chunk))
			require.NoError(t, err)
			// the pending liquidation is replayed the same way, and costs its gas
			fresh, err := testutil.QuoteOut(roundTrip(sim), params(tc.tokenIn, tc.tokenOut, tc.chunk))
			require.NoError(t, err)
			assert.Equal(t, res.TokenAmountOut.Amount.String(), fresh.TokenAmountOut.Amount.String())
			assert.Equal(t, res.Gas, fresh.Gas)
			assert.Greater(t, res.Gas, int64(217659))

			sim.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: params(tc.tokenIn, tc.tokenOut, tc.chunk).TokenAmountIn,
				TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
			decoded := roundTrip(sim)
			assert.Equal(t, testutil.LegacySim{IPoolSim: sim}.GetReserves(), decoded.GetReserves())
			for _, q := range []testutil.CalcAmountOutParams{
				params(tc.tokenIn, tc.tokenOut, tc.chunk), params(tc.tokenIn, tc.tokenOut, 10*tc.chunk),
				params(tc.tokenOut, tc.tokenIn, 1_000_000_000_000),
			} {
				want, wantErr := sim.CalcAmountOut(q)
				got, gotErr := testutil.QuoteOut(decoded, q)
				require.Equal(t, wantErr, gotErr)
				if wantErr == nil {
					assert.Equal(t, want.TokenAmountOut.Amount.String(), got.TokenAmountOut.Amount.String())
					assert.Equal(t, want.Gas, got.Gas)
				}
			}
		})
	}
}
