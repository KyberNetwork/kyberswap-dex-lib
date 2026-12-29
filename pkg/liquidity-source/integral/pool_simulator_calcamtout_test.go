package integral

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

func TestCalcAmtOutLimitBindsAndNilLimit(t *testing.T) {
	t.Parallel()

	sim := newParitySim(t)
	bind := swaplimit.NewInventory(DexTypeIntegral, map[string]*uint256.Int{_token1: uint256.NewInt(1)})
	_, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: _token0, Amount: *uint256.MustFromBig(_amount0In)},
		TokenOut:      _token1,
		Limit:         bind,
	})
	require.ErrorIs(t, err, ErrTR3A)

	_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: _token0, Amount: *uint256.MustFromBig(_amount0In)},
		TokenOut:      _token1,
	})
	require.ErrorIs(t, err, ErrNoSwapLimit)
}

func newParitySim(t *testing.T) *PoolSimulator {
	t.Helper()
	extraBytes, err := json.Marshal(Extra{
		IsEnabled:                true,
		SwapFee:                  _swapFee,
		Price:                    _price,
		InvertedPrice:            _invertedPrice,
		Token0LimitMin:           _token0LimitMin,
		Token1LimitMin:           _token1LimitMin,
		Token0LimitMaxMultiplier: _token0LimitMaxMultiplier,
		Token1LimitMaxMultiplier: _token1LimitMaxMultiplier,
	})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Reserves: entity.PoolReserves{_reserve0.String(), _reserve1.String()},
		Tokens: []*entity.PoolToken{
			{Address: _token0, Decimals: 18, Swappable: true},
			{Address: _token1, Decimals: 6, Swappable: true},
		},
		Extra: string(extraBytes),
	})
	require.NoError(t, err)
	return sim
}
