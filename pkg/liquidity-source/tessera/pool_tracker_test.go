package tessera

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Without poolState there is no order book to read, so the pool keeps the state it has.
func TestGetNewPoolState_FailedPoolState(t *testing.T) {
	stub := testutil.NewMulticallStub(t, func(common.Address, []byte) (bool, []byte) { return false, nil })
	p := entity.Pool{Tokens: []*entity.PoolToken{{Address: testBase}, {Address: testQuote}}, Extra: "old"}

	got, err := NewPoolTracker(&Config{}, stub.Client()).GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
	assert.ErrorIs(t, err, ErrPoolStateFailed)
	assert.Equal(t, p, got)
}

// A prefetch whose quote gave no amount in has no rate.
func TestCloneState_NilRate(t *testing.T) {
	sim := newParitySim(t)
	sim.extra.BaseToQuotePrefetches[2].Rate = nil

	clone := sim.CloneState()
	amtIn := pool.TokenAmt{Token: testBase, Amount: *uint256.NewInt(1000)}
	res, err := clone.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: amtIn, TokenOut: testQuote})
	require.NoError(t, err)
	clone.UpdateState(pool.UpdateStateParams{TokenAmountIn: amtIn, TokenAmountOut: *res.TokenAmountOut})
	want := newParitySim(t)
	want.extra.BaseToQuotePrefetches[2].Rate = nil
	assert.Equal(t, want, sim, "a swap on the clone leaves the original as it was")
}
