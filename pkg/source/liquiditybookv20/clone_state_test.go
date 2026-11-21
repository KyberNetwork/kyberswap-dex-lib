package liquiditybookv20

import (
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	cloneTokX = "0x000000000000000000000000000000000000000a"
	cloneTokY = "0x000000000000000000000000000000000000000b"
)

// newCloneTestPool builds a pool through the factory path (entity.Pool JSON -> NewPoolSimulator): 8 bins of X above
// the active bin, 8 of Y below, and both in the active bin, so swaps cross bins and move the active bin.
func newCloneTestPool(t *testing.T) *PoolSimulator {
	t.Helper()
	const active = 8388608
	e18 := "1000000000000000000000"
	var bins []string
	for i := -8; i <= 8; i++ {
		x, y := "0", "0"
		if i >= 0 {
			x = e18
		}
		if i <= 0 {
			y = e18
		}
		bins = append(bins, fmt.Sprintf(`{"id":%d,"reserveX":%s,"reserveY":%s}`, active+i, x, y))
	}
	ep := entity.Pool{
		Address:  "0x00000000000000000000000000000000000000f1",
		Exchange: "traderjoe-v20",
		Type:     DexTypeLiquidityBookV20,
		Tokens:   []*entity.PoolToken{{Address: cloneTokX, Swappable: true}, {Address: cloneTokY, Swappable: true}},
		Reserves: entity.PoolReserves{"9000000000000000000000", "9000000000000000000000"},
		Extra: `{"rpcBlockTimestamp":1700000100,"feeParameters":{"binStep":25,"baseFactor":5000,"filterPeriod":30,` +
			`"decayPeriod":600,"reductionFactor":5000,"variableFeeControl":40000,"protocolShare":1000,` +
			`"maxVolatilityAccumulated":350000,"volatilityAccumulated":0,"volatilityReference":0,"indexRef":` +
			fmt.Sprint(active) + `,"time":1700000000},"activeBinId":` + fmt.Sprint(active) + `,"bins":[` +
			strings.Join(bins, ",") + `]}`,
	}
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return sim
}

func TestCloneStateIsolatedCopy(t *testing.T) {
	e18 := func(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1e18)) }
	testutil.TestCloneIsolation(t, newCloneTestPool(t), []testutil.CloneSwap{
		{TokenIn: cloneTokX, TokenOut: cloneTokY, AmountIn: e18(1_500)},
		{TokenIn: cloneTokY, TokenOut: cloneTokX, AmountIn: e18(3_000)},
		{TokenIn: cloneTokX, TokenOut: cloneTokY, AmountIn: e18(500)},
	})
}

// A pool may carry a nil reserve (go-clone copies it as nil): CloneState must keep it nil, not panic.
func TestCloneStateNilReserve(t *testing.T) {
	sim := newCloneTestPool(t)
	sim.Info.Reserves[1] = nil
	cloned, ok := sim.CloneState().(*PoolSimulator)
	require.True(t, ok)
	require.Nil(t, cloned.Info.Reserves[1])
	require.Equal(t, sim.Info.Reserves[0], cloned.Info.Reserves[0])
	require.NotSame(t, sim.Info.Reserves[0], cloned.Info.Reserves[0])
}
