package mento

import (
	"context"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The oracle rate is valid at the snapshot block but long expired by wall-clock time. Indexing
// must evaluate the window at the snapshot; route finding must still reject it.
func TestIndexingQuotesAgedState(t *testing.T) {
	p := snapshotPool(t)
	quote := func(sim pool.IPoolSim) error {
		_, err := pool.DefaultCalcAmtOut(context.Background(), testutil.LegacySim{IPoolSim: sim}, pool.TokenAmount{Token: usdc, Amount: big.NewInt(1_000_000)}, usdm, nil)
		return err
	}

	indexed, err := pool.FactoryPoolSim(DexType)(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	require.NoError(t, quote(indexed))

	routed, err := pool.FactoryPoolSim(DexType)(pool.FactoryParams{
		EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true},
	})
	require.NoError(t, err)
	require.ErrorIs(t, quote(routed), ErrNoRecentRate)
}
