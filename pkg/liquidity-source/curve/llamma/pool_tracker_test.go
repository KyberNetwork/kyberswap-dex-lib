package llamma

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// The AMM charges at least dynamic_fee(), which exceeds fee() after an oracle jump.
func TestPoolTracker_ReadsDynamicFee(t *testing.T) {
	t.Parallel()
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"stop"}}`))
	}))
	defer srv.Close()

	tracker := NewPoolTracker(&Config{}, ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0x01")))
	_, err := tracker.getNewPoolState(context.Background(), entity.Pool{
		StaticExtra: "{}",
		Tokens:      []*entity.PoolToken{{}, {}},
	}, nil)

	assert.Error(t, err)
	selector := common.Bytes2Hex(crypto.Keccak256([]byte("dynamic_fee()"))[:4])
	assert.True(t, strings.Contains(string(body), selector))
}
