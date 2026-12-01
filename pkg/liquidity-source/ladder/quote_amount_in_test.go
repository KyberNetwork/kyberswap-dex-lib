package ladder

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// exactOutSim opts the bare ladder into exact-out the way embedders do.
type exactOutSim struct{ *PoolSimulator }

func (s exactOutSim) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	return s.QuoteAmountIn(params)
}

// The ladder must not satisfy IPoolExactOutSimulator itself: RegisterFactory
// would then enable exact-out for every embedder, even ones overriding CalcAmountOut.
func TestPoolSimulator_NotExactOutByDefault(t *testing.T) {
	_, ok := any(&PoolSimulator{}).(pool.IPoolExactOutSimulator)
	assert.False(t, ok)
}

const plateauLadder = `"{\"l\":[[[1000000000000,1000000],[2000000000000,1900000],[3000000000000,1900000]],` +
	`[[1000000,900000000000],[5000000,4000000000000]]]}"`

func quoteIn(t *testing.T, sim *PoolSimulator, amountOut string) (*big.Int, error) {
	t.Helper()
	res, err := sim.QuoteAmountIn(pool.CalcAmountInParams{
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

	// Reserve and inventory caps reject before the spline.
	_, err = sim.QuoteAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: testToken0, Amount: bignumber.NewBig10("1" + "0000000000000000000000")},
		TokenIn:        testToken1,
	})
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)

	// Inside the (0,0) anchor segment and an interior segment, the round trip holds.
	testutil.TestCalcAmountIn(t, exactOutSim{sim})
}

func TestPoolSimulator_QuoteAmountInAfterUpdateBalance(t *testing.T) {
	t.Parallel()
	sim := newTestPool(t, plateauLadder)
	sim.UpdateBalance(pool.UpdateBalanceParams{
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
