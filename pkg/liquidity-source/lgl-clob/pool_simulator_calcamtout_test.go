package lglclob

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// TestCalcAmtOutSwapLimit quotes both book directions with no limit, a loose limit, and a limit that binds on the
// output token. The pool has a market maker, so the limit applies.
func TestCalcAmtOutSwapLimit(t *testing.T) {
	t.Parallel()

	const maker = "0x125f12a1938b97f11fdc35b1a5fb4d5217cda50b"
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(wxtzWethPoolJSON), &ep))
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(ep.Extra), &extra))
	extra.Maker = maker
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)
	ep.Extra = string(extraBytes)
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)

	wxtz, weth := sim.Info.Tokens[0], sim.Info.Tokens[1]
	cases := []struct {
		name, tokenIn, tokenOut, amount string
	}{
		{"x-to-y", wxtz, weth, "12000000000000000000000"},
		{"x-to-y-small", wxtz, weth, "1000000000000000000"},
		{"y-to-x", weth, wxtz, "1000000000000000"},
	}

	limits := map[string]*uint256.Int{
		"none":      nil,
		"loose":     uint256.MustFromDecimal("1000000000000000000000000"),
		"binds-out": uint256.NewInt(1),
	}
	for name, lim := range limits {
		for _, c := range cases {
			var swapLimit pool.SwapLimit
			if lim != nil {
				swapLimit = swaplimit.NewInventory(valueobject.ExchangeHanji, map[string]*uint256.Int{
					sim.limitKey(c.tokenOut): lim,
				})
			}
			_, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
				TokenAmountIn: pool.TokenAmt{Token: c.tokenIn, Amount: *uint256.MustFromDecimal(c.amount)},
				TokenOut:      c.tokenOut,
				Limit:         swapLimit,
			})
			if name == "binds-out" {
				require.ErrorIs(t, err, pool.ErrNotEnoughInventory, "%s limit must bind", c.name)
			} else {
				require.NoError(t, err, "%s/%s", name, c.name)
			}
		}
	}
}
