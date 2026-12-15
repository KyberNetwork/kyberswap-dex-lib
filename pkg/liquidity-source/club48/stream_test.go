package club48

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/require"
)

type pammAPI struct{}

// SubscribeNewQuotesV1 pushes one frame, the shape of docs/api-guide.md section 3.2.
func (pammAPI) SubscribeNewQuotesV1(ctx context.Context, _ map[string]any) (*rpc.Subscription, error) {
	notifier, _ := rpc.NotifierFromContext(ctx)
	sub := notifier.CreateSubscription()
	go func() {
		_ = notifier.Notify(sub.ID, map[string]any{
			"blockNumber": 100,
			"venues": []map[string]any{
				{"router": "0x01", "overrides": map[string]any{"0x00000000000000000000000000000000000000aa": map[string]string{
					"0x" + strings.Repeat("0", 63) + "1": "0x" + strings.Repeat("0", 63) + "2"}}},
				{"router": "0x02", "overrides": map[string]any{"0x00000000000000000000000000000000000000aa": map[string]string{
					"0x" + strings.Repeat("0", 63) + "3": "0x" + strings.Repeat("0", 63) + "4"}}},
			},
		})
	}()
	return sub, nil
}

func TestStreamMergesFramesAndSendsKey(t *testing.T) {
	srv := rpc.NewServer()
	require.NoError(t, srv.RegisterName("pamm", pammAPI{}))
	ws := srv.WebsocketHandler([]string{"*"})
	var key string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key = r.Header.Get("x-48-api-key")
		ws.ServeHTTP(w, r)
	}))
	defer ts.Close()

	s := Shared(Config{URL: "ws" + strings.TrimPrefix(ts.URL, "http"), APIKey: "k"})
	require.Eventually(t, func() bool { return len(s.State(time.Minute).Overrides) > 0 }, 5*time.Second, 20*time.Millisecond)
	st := s.State(time.Minute)
	require.Equal(t, "k", key)
	require.EqualValues(t, 100, st.BlockNumber.Uint64())
	require.True(t, st.PinNumber)
	// Both routers' slots on the same account merge into one override.
	require.Len(t, st.Overrides[common.HexToAddress("0xaa")].StateDiff, 2)
	// A frame older than maxAge is not used.
	time.Sleep(5 * time.Millisecond)
	require.Empty(t, s.State(time.Millisecond).Overrides)
	require.Nil(t, Shared(Config{}))
}
