package caliberprop

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// A reverted batchQuote leaves no results to slice: the tracker must fail, not panic.
func TestPoolTracker_BatchQuoteReverted(t *testing.T) {
	t.Parallel()
	responder := testutil.NewMethodResponder(t, caliberABI).
		Set(methodGetPoolBalances, uint64Big(1e18), uint64Big(1e18))
	tracker, err := NewPoolTracker(&Config{}, testutil.NewMulticallStub(t, responder.Respond).Client())
	require.NoError(t, err)

	_, err = tracker.GetNewPoolState(t.Context(), entity.Pool{
		Address:     "0x01",
		StaticExtra: `{"a":"0x0000000000000000000000000000000000000002"}`,
		Tokens: []*entity.PoolToken{
			{Address: "0x0000000000000000000000000000000000000003", Decimals: 18},
			{Address: "0x0000000000000000000000000000000000000004", Decimals: 18},
		},
		Reserves: entity.PoolReserves{"0", "0"},
	}, pool.GetNewPoolStateParams{})

	require.ErrorIs(t, err, ErrNoQuotes)
}

func uint64Big(v uint64) *big.Int { return new(big.Int).SetUint64(v) }
