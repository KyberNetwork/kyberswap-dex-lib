package poolparty

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/graphql"
)

// One negative publicAmountAvailable must not fail the page: the cursor would never move past it.
func TestGetNewPools_NegativeAmountIsZero(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"Pool":[
			{"id":"a","poolAddress":"0xa","tokenAddress":"0x1","publicAmountAvailable":"-5","createdAtTimestamp":"1"},
			{"id":"b","poolAddress":"0xb","tokenAddress":"0x2","publicAmountAvailable":"7","createdAtTimestamp":"2"}]}}`))
	}))
	defer srv.Close()

	pools, cursor, err := NewPoolsListUpdater(&Config{DexID: DexType, ChainID: 1},
		graphql.NewClient(srv.URL)).GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 2)
	assert.Equal(t, "0", pools[0].Reserves[1])
	assert.Equal(t, "7", pools[1].Reserves[1])
	assert.JSONEq(t, `{"lastCreatedAtTimestamp":2,"lastPoolIds":["b"]}`, string(cursor))
}
