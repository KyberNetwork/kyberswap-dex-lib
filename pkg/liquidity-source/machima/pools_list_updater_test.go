package machima

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	graphqlpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/graphql"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// createdAt becomes the pool's int64 timestamp and the uint64 cursor: a value that does not fit must fail the batch
// with the cursor unmoved, not wrap to a negative timestamp.
func TestGetNewPools_CreatedAt(t *testing.T) {
	t.Parallel()
	rpc := testutil.NewMulticallStub(t, func(common.Address, []byte) (bool, []byte) { return false, nil })
	for createdAt, ok := range map[string]bool{"1782288712": true, "9223372036854775808": false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"data":{"pools":[{"id":"0x1","token0":{"id":"0x2"},"token1":{"id":"0x3"},`+
				`"tradedToken":"0x2","createdAt":"%s"}]}}`, createdAt)
		}))
		defer srv.Close()
		cursor := []byte(`{"lastCreatedAtTimestamp":5}`)
		pools, got, err := NewPoolsListUpdater(&Config{}, rpc.Client(),
			graphqlpkg.NewClient(srv.URL)).GetNewPools(context.Background(), cursor)
		if !ok {
			require.Error(t, err)
			assert.Equal(t, cursor, got)
			continue
		}
		require.NoError(t, err)
		require.Len(t, pools, 1)
		assert.EqualValues(t, 1782288712, pools[0].Timestamp)
		assert.JSONEq(t, `{"lastCreatedAtTimestamp":1782288712}`, string(got))
	}
}
