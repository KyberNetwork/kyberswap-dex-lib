package msgpack

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	oortprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/oort-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestOortPropRoundTrip(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Funded LP fixture from oort-math tests/pool.rs. The first swap pays a rebate.
		units := *uint256.MustFromDecimal("51922968585348276285304963292200960000000000000000")
		raw, err := json.Marshal(oortprop.Extra{
			ExpiresAtMs:    time.Now().Add(time.Second).UnixMilli(),
			ExecutorExempt: true,
			Snapshot: oortprop.Snapshot{
				Reserve0: uint256.Int{20_000_000_000}, Reserve1: uint256.Int{2_000_000_000_000},
				Decimals0: 8, Decimals1: 6, Oracle: oortprop.OracleQuote{PriceE6: 100_000_000},
				Parameters: oortprop.CurveParameters{
					LinearCoefficientX60: 1152944563036939113, Lambda1X58: 3249580082870103034,
					AlphaX60: 299283887213825, Lambda2X58: 637619197868744831,
				},
				Fees: oortprop.FeeState{
					TotalUnits: *new(uint256.Int).Add(&units, &units), ProtocolUnits: units,
					TotalShares: uint256.Int{1_000_000_000_000}, ProtocolWeight: uint256.Int{7_500_000_000_000_000},
					HighestFloor: *int256.MustFromDec("-20769187434139310514121985316880383"), HasFloor: true,
				},
			},
		})
		require.NoError(t, err)
		p := entity.Pool{
			Type: oortprop.DexType, Tokens: []*entity.PoolToken{{Address: "a"}, {Address: "b"}},
			Reserves: entity.PoolReserves{"20000000000", "2000000000000"}, BlockNumber: 102, Extra: string(raw),
		}
		sim, err := oortprop.NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
		require.NoError(t, err)
		params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: "a", Amount: uint256.Int{5_000_000_000}}, TokenOut: "b"}
		first, err := sim.CalcAmtOut(params)
		require.NoError(t, err)
		sim.UpdateState(pool.UpdateStateParams{SwapInfo: first.SwapInfo})
		data, err := EncodePoolSimsMap(map[string]pool.IPoolSim{"p": sim})
		require.NoError(t, err)
		restored, err := DecodePoolSimsMap(data)
		require.NoError(t, err)
		got := restored["p"]
		require.Equal(t, sim, got)
		testutil.TestCloneStateIPoolSim(t, got, params)
		next, err := got.CalcAmtOut(params)
		require.NoError(t, err)
		require.NotEqual(t, first.TokenAmountOut, next.TokenAmountOut)
		want, err := sim.CalcAmtOut(params)
		require.NoError(t, err)
		require.Equal(t, want, next)
		time.Sleep(time.Second)
		_, err = got.CalcAmtOut(params)
		require.Error(t, err)
	})
}
