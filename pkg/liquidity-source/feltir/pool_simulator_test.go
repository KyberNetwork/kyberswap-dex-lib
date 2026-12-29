package feltir

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

const (
	testToken0 = "0x1111111111111111111111111111111111111111"
	testToken1 = "0x2222222222222222222222222222222222222222"
)

func newParitySim(t *testing.T) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(Extra{Samples: [2][][2]*uint256.Int{
		{{uint256.NewInt(1000), uint256.NewInt(990)}, {uint256.NewInt(10000), uint256.NewInt(9800)}, {uint256.NewInt(100000), uint256.NewInt(95000)}},
		{{uint256.NewInt(1000), uint256.NewInt(1010)}, {uint256.NewInt(10000), uint256.NewInt(10100)}, {uint256.NewInt(100000), uint256.NewInt(102000)}},
	}})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address:     "0xpool",
		Exchange:    "feltir",
		Type:        DexType,
		Tokens:      []*entity.PoolToken{{Address: testToken0}, {Address: testToken1}},
		Reserves:    []string{"1000000000", "1000000000"},
		Extra:       string(extra),
		StaticExtra: `{"feltirAddress":"0x3333333333333333333333333333333333333333"}`,
	})
	require.NoError(t, err)
	return sim
}

// TestCalcAmtOutGolden pins outputs to values worked out from the fixture, so a core math change fails.
func TestCalcAmtOutGolden(t *testing.T) {
	t.Parallel()

	sim := newParitySim(t)
	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testToken0, Amount: *uint256.NewInt(5000)},
		TokenOut:      testToken1,
	})
	require.NoError(t, err)
	require.Equal(t, "4950", res.TokenAmountOut.Amount.Dec())
}

func TestCalcAmtOutLimitBinds(t *testing.T) {
	t.Parallel()

	sim := newParitySim(t)
	limit := swaplimit.NewInventory(DexType, map[string]*uint256.Int{testToken1: uint256.NewInt(1)})
	_, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: testToken0, Amount: *uint256.NewInt(5000)},
		TokenOut:      testToken1,
		Limit:         limit,
	})
	require.ErrorIs(t, err, pool.ErrNotEnoughInventory)
}
