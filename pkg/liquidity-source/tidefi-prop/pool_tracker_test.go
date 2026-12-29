package tidefiprop

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
)

// TideFi's quote caps amountIn at what the engine will actually fill and
// returns that cap, so every probe beyond it comes back as an identical
// (amountIn, amountOut) pair. Keeping those repeats makes consecutive ladder
// points share the same x, which turns the spline's secant into 0/0 and
// panics the simulator, so only the first one may survive.
func TestCollectLadder_DropsCappedRepeats(t *testing.T) {
	t.Parallel()

	results := []quoteResult{
		{AmountIn: uint256.NewInt(100), AmountOut: uint256.NewInt(200)},
		{AmountIn: uint256.NewInt(400), AmountOut: uint256.NewInt(700)},
		{AmountIn: uint256.NewInt(546), AmountOut: uint256.NewInt(900)},
		{AmountIn: uint256.NewInt(546), AmountOut: uint256.NewInt(900)},
		{AmountIn: uint256.NewInt(546), AmountOut: uint256.NewInt(900)},
		// Reverted (nil) and zero-output probes are still dropped.
		{AmountIn: nil, AmountOut: uint256.NewInt(1)},
		{AmountIn: uint256.NewInt(700), AmountOut: uint256.NewInt(0)},
	}

	assert.Equal(t, []ladder.Point{{100, 200}, {400, 700}, {546, 900}}, collectLadder(results))
}

// The makers' funds sit in the engine behind TideFi, not in TideFi itself, and
// TideFi can repoint the engine. Reserves must follow getEngine(), and an
// unchanged engine must cost one multicall.
func TestFetchBalances_FollowsEngine(t *testing.T) {
	t.Parallel()

	engine := common.HexToAddress("0x1")
	calls := 0
	tr := NewPoolTracker(&Config{}, nil)
	tr.readEngine = func(_ context.Context, _ string, holder common.Address, _ []*entity.PoolToken,
	) (common.Address, []*uint256.Int, *big.Int, error) {
		calls++
		balance := uint256.NewInt(0)
		if holder == engine {
			balance = uint256.NewInt(engine.Big().Uint64())
		}
		return engine, []*uint256.Int{balance}, big.NewInt(1), nil
	}
	fetch := func() int64 {
		balances, _, err := tr.fetchBalances(t.Context(), "tidefi", nil)
		require.NoError(t, err)
		return int64(balances[0].Uint64())
	}

	assert.EqualValues(t, 1, fetch())
	assert.EqualValues(t, 1, fetch())
	assert.Equal(t, 3, calls) // resolve + read, then one read

	engine = common.HexToAddress("0x2")
	assert.EqualValues(t, 2, fetch())
	assert.Equal(t, 5, calls)

	engine = common.Address{}
	_, _, err := tr.fetchBalances(t.Context(), "tidefi", nil)
	assert.ErrorIs(t, err, ErrNoEngine)
}
