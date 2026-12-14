package angletransmuter

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestCalcAmountOut_InvalidTokensRejected(t *testing.T) {
	const (
		collateral = "0x1abaea1f7c830bd89acc67ec4af516284b1bc33c"
		agToken    = "0x1a7e4e63778b4f12a199c062f3efdd288afcbce8"
	)

	testCases := []struct {
		name     string
		mutate   func(p *PoolSimulator)
		tokenIn  string
		tokenOut string
	}{
		{name: "agToken to itself", tokenIn: agToken, tokenOut: agToken},
		{name: "collateral to itself", tokenIn: collateral, tokenOut: collateral},
		{
			name:     "collateral missing from state",
			mutate:   func(p *PoolSimulator) { delete(p.Transmuter.Collaterals, collateral) },
			tokenIn:  collateral,
			tokenOut: agToken,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			p := getPool()
			if tc.mutate != nil {
				tc.mutate(&p)
			}

			var res *pool.CalcAmountOutResult
			var err error
			require.NotPanics(t, func() {
				res, err = p.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: setUInt("1000000000000000000").ToBig()},
					TokenOut:      tc.tokenOut,
				})
			})
			require.Nil(t, res)
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
}
