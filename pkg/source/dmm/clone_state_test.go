package dmm

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The swaps write both the reserves and the virtual reserves by index: a clone must carry slices of its own.
func TestCloneStateIsolatedCopy(t *testing.T) {
	const a, b = "0x000000000000000000000000000000000000000a", "0x000000000000000000000000000000000000000b"
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  "0x00000000000000000000000000000000000000f1",
		Exchange: DexTypeDMM,
		Type:     DexTypeDMM,
		Tokens:   []*entity.PoolToken{{Address: a, Swappable: true}, {Address: b, Swappable: true}},
		Reserves: entity.PoolReserves{"1000000000000000000000000", "2000000000000000000000000"},
		Extra: `{"vReserves":["3000000000000000000000000","6000000000000000000000000"],` +
			`"feeInPrecision":"3000000000000000"}`,
	})
	require.NoError(t, err)
	e18 := func(n int64) *big.Int { return new(big.Int).Mul(big.NewInt(n), big.NewInt(1e18)) }
	testutil.TestCloneIsolation(t, sim, []testutil.CloneSwap{
		{TokenIn: a, TokenOut: b, AmountIn: e18(1_000)},
		{TokenIn: b, TokenOut: a, AmountIn: e18(30_000)},
		{TokenIn: a, TokenOut: b, AmountIn: e18(5_000)},
	})
}
