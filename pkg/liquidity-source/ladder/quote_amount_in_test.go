package ladder

import (
	"math/big"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// exactOutSim opts the bare ladder into exact-out the way embedders do.
type exactOutSim struct{ *PoolSimulator }

func (s exactOutSim) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	return s.QuoteAmountIn(params)
}

// The ladder must not satisfy ICalcAmtIn itself: RegisterFactory
// would then enable exact-out for every embedder, even ones overriding CalcAmtOut.
func TestPoolSimulator_NotExactOutByDefault(t *testing.T) {
	_, ok := any(&PoolSimulator{}).(pool.ICalcAmtIn)
	assert.False(t, ok)
}

const plateauLadder = `"{\"l\":[[[1000000000000,1000000],[2000000000000,1900000],[3000000000000,1900000]],` +
	`[[1000000,900000000000],[5000000,4000000000000]]]}"`

func quoteIn(t *testing.T, sim *PoolSimulator, amountOut string) (*big.Int, error) {
	t.Helper()
	res, err := testutil.CalcAmountInNative(exactOutSim{sim}, testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: testToken1, Amount: bignumber.NewBig10(amountOut)},
		TokenIn:        testToken0,
	})
	if err != nil {
		return nil, err
	}
	return res.TokenAmountIn.Amount, nil
}

func TestPoolSimulator_QuoteAmountIn(t *testing.T) {
	t.Parallel()
	sim := newTestPool(t, plateauLadder)

	// Exact probe hit, and the plateau's first point (the minimal input), not its end.
	in, err := quoteIn(t, sim, "1000000")
	require.NoError(t, err)
	assert.Equal(t, "1000000000000", in.String())
	in, err = quoteIn(t, sim, "1900000")
	require.NoError(t, err)
	assert.Equal(t, "2000000000000", in.String())

	// Past the ladder: no extrapolation, like CalcAmountOut.
	_, err = quoteIn(t, sim, "1900001")
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)

	// An empty ladder is no quote, not a liquidity failure, as in CalcAmountOut.
	_, err = testutil.LegacySim{IPoolSim: exactOutSim{newTestPool(t, `"{}"`)}}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: testToken1, Amount: bignumber.NewBig10("1")},
		TokenIn:        testToken0,
	})
	assert.ErrorIs(t, err, ErrNoQuote)

	// Reserve and inventory caps reject before the spline.
	_, err = testutil.LegacySim{IPoolSim: exactOutSim{sim}}.CalcAmountIn(testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: testToken0, Amount: bignumber.NewBig10("1" + "0000000000000000000000")},
		TokenIn:        testToken1,
	})
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)

	// Inside the (0,0) anchor segment and an interior segment, the round trip holds.
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: exactOutSim{sim}})
}

func TestPoolSimulator_QuoteAmountInAfterUpdateBalance(t *testing.T) {
	t.Parallel()
	sim := newTestPool(t, plateauLadder)
	testutil.LegacySim{IPoolSim: sim}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testToken0, Amount: bignumber.NewBig10("1000000000000")},
		TokenAmountOut: pool.TokenAmount{Token: testToken1, Amount: bignumber.NewBig10("1000000")},
	})

	// The second fill starts where the first ended: 900000 more costs the next 1e12.
	in, err := quoteIn(t, sim, "900000")
	require.NoError(t, err)
	assert.Equal(t, "1000000000000", in.String())
	_, err = quoteIn(t, sim, "900001")
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
}

// The exact-out contract: CalcAmountOut(amountIn) never falls short of the
// requested amountOut, not even by the 1 wei that float rounding loses.
func TestPoolSimulator_QuoteAmountInNeverShort(t *testing.T) {
	t.Parallel()
	sim := newTestPool(t, `"{\"l\":[[[100000000000000000,180000000],[500000000000000000,895000000],`+
		`[1000000000000000000,1780000000]],[[180000000,100000000000000000],[900000000,499000000000000000]]]}"`)
	tokens := sim.GetTokens()
	for d, maxOut := range []float64{1.78e9, 4.99e17} {
		tokenIn, tokenOut := tokens[d], tokens[1-d]
		for range 5000 {
			amountOut, _ := big.NewFloat(1 + maxOut*rand.Float64()).Int(nil)
			res, err := testutil.LegacySim{IPoolSim: exactOutSim{sim}}.CalcAmountIn(testutil.CalcAmountInParams{
				TokenAmountOut: pool.TokenAmount{Token: tokenOut, Amount: amountOut}, TokenIn: tokenIn,
			})
			require.NoError(t, err)
			out, err := testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: *res.TokenAmountIn, TokenOut: tokenOut})
			require.NoError(t, err)
			require.GreaterOrEqual(t, out.TokenAmountOut.Amount.Cmp(amountOut), 0, "short for %s", amountOut)
		}
	}
}
