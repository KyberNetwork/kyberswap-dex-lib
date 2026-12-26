package saddle

import (
	"math/big"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// D cached at construction quotes the same as solving it per quote, also once UpdateBalance has dropped it: for a
// solvable state, for one whose D fails, and while A ramps (where the cached A is checked against the current one).
func TestDCacheMatchesSolving(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ reserves, extra string }{
		"solvable": {"64752405287155128155,426593278742302082683,66589357932477536907",
			`{"initialA":"48000","futureA":"92000","initialATime":1652287436,"futureATime":1653655053,"swapFee":"4000000","adminFee":"5000000000"}`},
		"zero coin": {"0,426593278742302082683,66589357932477536907",
			`{"initialA":"48000","futureA":"92000","initialATime":1652287436,"futureATime":1653655053,"swapFee":"4000000","adminFee":"5000000000"}`},
		"ramping": {"64752405287155128155,426593278742302082683,66589357932477536907",
			`{"initialA":"48000","futureA":"92000","initialATime":1652287436,"futureATime":4102444800,"swapFee":"4000000","adminFee":"5000000000"}`},
	} {
		t.Run(name, func(t *testing.T) {
			reserves := append(entity.PoolReserves(strings.Split(c.reserves, ",")), "553429429583268691085")
			sim, err := NewPoolSimulator(entity.Pool{Reserves: reserves,
				Tokens:      []*entity.PoolToken{{Address: "A"}, {Address: "B"}, {Address: "C"}},
				Extra:       c.extra,
				StaticExtra: `{"lpToken":"LP","precisionMultipliers":["1","1","1"]}`,
			})
			require.NoError(t, err)
			same := func() {
				plain := *sim
				plain.dCache = dCache{}
				for _, in := range []string{"A", "B", "C"} {
					for _, out := range []string{"A", "B", "C"} {
						for amount := big.NewInt(1); amount.BitLen() < 80; amount.Mul(amount, big.NewInt(9)) {
							param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: in,
								Amount: new(big.Int).Set(amount)}, TokenOut: out}
							want, wantErr := plain.CalcAmountOut(param)
							got, gotErr := sim.CalcAmountOut(param)
							require.Equal(t, wantErr, gotErr)
							require.Equal(t, want, got)
						}
					}
				}
			}
			same()
			param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "B",
				Amount: big.NewInt(1e18)}, TokenOut: "C"}
			if res, err := sim.CalcAmountOut(param); err == nil {
				sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: param.TokenAmountIn,
					TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
				same()
			}
		})
	}
}
