package tracker

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// storage answers the storage reader: each slot's word is the slot itself.
type storage struct{}

func (storage) Call(msg struct{ Data hexutil.Bytes }, _ map[string]any, _ *map[common.Address]any) hexutil.Bytes {
	return msg.Data
}

// A large read goes out in requests of at most maxCallsPerRequest storage calls, each well under the megabytes a
// node refuses, and every slot gets its word.
func TestFetchBoundsRequests(t *testing.T) {
	t.Parallel()
	server := rpc.NewServer()
	require.NoError(t, server.RegisterName("eth", storage{}))
	var (
		mu     sync.Mutex
		bodies []int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, len(b))
		mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(b))
		server.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	client, err := rpc.DialHTTP(srv.URL)
	require.NoError(t, err)
	t.Cleanup(client.Close)

	slots := make([]uint256.Int, 5*maxCallsPerRequest*maxSlotsPerCall/2) // two and a half requests
	for i := range slots {
		slots[i].SetUint64(uint64(i) + 1)
	}
	w := &words{reader: &Reader{client: client}, read: map[uint256.Int]uint256.Int{}, at: map[string]any{}}
	require.NoError(t, w.fetch(t.Context(), slots))

	mu.Lock()
	defer mu.Unlock()
	assert.Len(t, bodies, 3)
	for _, n := range bodies {
		assert.Less(t, n, 1_200_000)
	}
	for i := range slots {
		assert.Equal(t, slots[i], w.read[slots[i]])
	}
}
