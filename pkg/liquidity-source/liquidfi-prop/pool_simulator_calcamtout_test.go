package liquidfiprop

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

func TestCalcAmtOutLimitBinds(t *testing.T) {
	t.Parallel()

	sim := newSim(t, nil, false)
	limit := swaplimit.NewInventory(DexType, map[string]*uint256.Int{vault + ":" + wbnb: uint256.NewInt(1)})
	_, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: usdt, Amount: *uint256.MustFromDecimal(usdtIn(1500))},
		TokenOut:      wbnb,
		Limit:         limit,
	})
	require.ErrorIs(t, err, pool.ErrNotEnoughInventory)
}
