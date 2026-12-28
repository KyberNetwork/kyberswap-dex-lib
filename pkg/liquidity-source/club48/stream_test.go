package club48

import (
	"context"
	"encoding/json"
	"fmt"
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

// The last frame of each of the last three block numbers is kept, the newest first; State stays the newest alone. A
// late frame of an older block moves none of the newer ones, and a block number too high holds its place 2 s at most.
func TestStreamKeepsTheLastThreeBlocks(t *testing.T) {
	require.Nil(t, (*Stream)(nil).Frames(time.Minute))
	s := &Stream{}
	require.Empty(t, s.Frames(time.Minute))
	slot := common.HexToHash("0x1")
	push := func(block uint64, word string) {
		var f frame
		require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(`{"blockNumber":%d,"venues":[{"overrides":{"%s":{"%s":"%s"}}}]}`,
			block, common.HexToAddress("0xaa"), slot, common.HexToHash(word))), &f))
		s.keep(f)
	}
	kept := func() (out [][2]uint64) {
		for _, st := range s.Frames(time.Minute) {
			require.True(t, st.PinNumber)
			out = append(out, [2]uint64{st.BlockNumber.Uint64(),
				st.Overrides[common.HexToAddress("0xaa")].StateDiff[slot].Big().Uint64()})
		}
		return out
	}
	push(100, "0x1")
	push(101, "0x2")
	push(101, "0x3")
	require.Equal(t, [][2]uint64{{101, 3}, {100, 1}}, kept())
	push(102, "0x4")
	push(103, "0x5")
	require.Equal(t, [][2]uint64{{103, 5}, {102, 4}, {101, 3}}, kept())
	push(101, "0x6")
	push(99, "0x7")
	require.Equal(t, [][2]uint64{{103, 5}, {102, 4}, {101, 6}}, kept())
	require.EqualValues(t, 103, s.State(time.Minute).BlockNumber.Uint64())
	push(1_000_000, "0x8")
	(*s.last.Load())[0].at = time.Now().Add(-DefaultMaxAge)
	push(104, "0x9")
	require.Equal(t, [][2]uint64{{104, 9}, {103, 5}, {102, 4}}, kept())
	time.Sleep(5 * time.Millisecond)
	require.Empty(t, s.Frames(time.Millisecond))
}
