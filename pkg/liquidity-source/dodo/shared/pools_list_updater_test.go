package shared

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	graphqlpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/graphql"
)

// A nil error with empty metadata would reset the stored cursor.
func TestGetNewPoolsByType_BadTimestamp(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"pairs":[{"id":"0x1","createdAtTimestamp":"x"}]}}`))
	}))
	t.Cleanup(srv.Close)

	_, _, err := NewPoolsListUpdater(&Config{}, graphqlpkg.NewClient(srv.URL)).
		GetNewPoolsByType(t.Context(), "", "", Metadata{LastCreatedAtTimestamp: 1})

	require.Error(t, err)
}
