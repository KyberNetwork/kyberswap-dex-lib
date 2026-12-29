package generic_simple_rate

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// A stored null rate panics the simulator, so a failed rate call must not update the pool.
func TestPoolTracker_FailedRateCall(t *testing.T) {
	t.Parallel()
	stub := testutil.NewMulticallStub(t, testutil.NewMethodResponder(t, rateABI).Respond)
	tracker, err := NewPoolTracker(&Config{RateMethod: "rate", IsRateUpdatable: true}, stub.Client())
	require.NoError(t, err)

	_, err = tracker.GetNewPoolState(t.Context(),
		entity.Pool{Address: "0x0000000000000000000000000000000000000001", Extra: "{}"},
		pool.GetNewPoolStateParams{})

	require.ErrorIs(t, err, ErrStateRead)
}
