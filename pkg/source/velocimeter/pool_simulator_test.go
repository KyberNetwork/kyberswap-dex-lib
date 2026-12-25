package velocimeter

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestCalcAmountOut(t *testing.T) {
	t.Parallel()
	// test data from https://ftmscan.com/address/0x0e8f117a563be78eb5a391a066d0d43dd187a9e0#readContract#F8
	testcases := []struct {
		in                string
		inAmount          string
		out               string
		expectedOutAmount string
	}{
		{"b", "100", "a", "40"},
		{"a", "100000000000", "b", "243206804406"},
	}

	sim, err := NewPoolSimulator(entity.Pool{
		Exchange:    "",
		Type:        "",
		SwapFee:     0.003, // from factory getFee https://ftmscan.com/address/0x472f3c3c9608fe0ae8d702f3f8a2d12c410c881a#readContract#F6
		Reserves:    entity.PoolReserves{"257894248517799332584152", "629103671583531892529021"},
		Tokens:      []*entity.PoolToken{{Address: "a", Decimals: 18}, {Address: "b", Decimals: 18}},
		StaticExtra: "{\"stable\": false}",
	})
	require.Nil(t, err)
	p := testutil.LegacySim{IPoolSim: sim}

	assert.Equal(t, []string{"a"}, p.CanSwapTo("b"))
	assert.Equal(t, []string{"b"}, p.CanSwapTo("a"))

	for idx, tc := range testcases {
		t.Run(fmt.Sprintf("test %d", idx), func(t *testing.T) {

			amountIn := pool.TokenAmount{Token: tc.in, Amount: bignumber.NewBig10(tc.inAmount)}
			out, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
				return p.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: amountIn,
					TokenOut:      tc.out,
				})
			})
			require.Nil(t, err)
			assert.Equal(t, bignumber.NewBig10(tc.expectedOutAmount), out.TokenAmountOut.Amount)
			assert.Equal(t, tc.out, out.TokenAmountOut.Token)
		})
	}
}
