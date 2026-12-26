package stable

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The invariant cached at construction quotes the same as solving it per quote, and UpdateState drops it.
func TestInvariantCacheMatchesSolving(t *testing.T) {
	t.Parallel()
	for _, reserves := range [][2]string{{"1152882153159026494", "873225053252443292"}, {"1", "873225053252443292"},
		{"0", "0"}} {
		sim := newCloneTestPool(t, "0xpool", reserves[0], reserves[1])
		same := func() {
			plain := *sim
			plain.invariant = nil
			for _, pair := range [][2]string{{cloneTokenA, cloneTokenB}, {cloneTokenB, cloneTokenA}} {
				for amount := uint64(1); amount < 1e19; amount *= 7 {
					param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: pair[0],
						Amount: *uint256.NewInt(amount)}, TokenOut: pair[1]}
					want, wantErr := plain.CalcAmtOut(param)
					got, gotErr := sim.CalcAmtOut(param)
					require.Equal(t, wantErr, gotErr)
					require.Equal(t, want, got)
				}
			}
		}
		same()
		param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: cloneTokenA,
			Amount: *uint256.NewInt(1e17)}, TokenOut: cloneTokenB}
		if res, err := sim.CalcAmtOut(param); err == nil {
			sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: param.TokenAmountIn,
				TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
			require.Nil(t, sim.invariant)
			same()
		}
	}
}
