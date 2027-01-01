package redemption

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
)

// A multicall answer without one result per call decodes to no block, with no error.
func TestPoolTracker_NoBlockNumber(t *testing.T) {
	t.Parallel()
	// (blockNumber 1, blockHash 0, no results)
	result := "0x" + strings.Repeat("0", 63) + "1" + strings.Repeat("0", 64) +
		strings.Repeat("0", 62) + "60" + strings.Repeat("0", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":"`+result+`"}`)
	}))
	defer server.Close()

	client := ethrpc.New(server.URL).SetMulticallContract(common.HexToAddress("0x1"))
	tracker := &PoolTracker{ethrpcClient: client}
	_, err := tracker.getNewPoolState(t.Context(), testSimEntity(t), nil)
	assert.ErrorIs(t, err, ErrNoBlockNumber)
}
