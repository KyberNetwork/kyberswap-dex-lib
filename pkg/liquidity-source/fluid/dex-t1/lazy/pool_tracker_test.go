package lazy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	dexT1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-t1"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// rpcHeadMock answers eth_blockNumber with successive heads and records the block tag of every
// eth_call, refusing all call data. It exposes which height a refresh pins its reads to: on
// Arbitrum the multicall's Solidity block.number is the L1 height, so a refresh must only ever
// use the eth_blockNumber (L2) height as its block tag.
type rpcHeadMock struct {
	mu    sync.Mutex
	heads []string
	n     int
	tags  []string
}

func (m *rpcHeadMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch req.Method {
	case "eth_blockNumber":
		h := m.heads[min(m.n, len(m.heads)-1)]
		m.n++
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":%q}`, h)
	case "eth_call":
		var tag string
		if len(req.Params) > 1 {
			_ = json.Unmarshal(req.Params[1], &tag)
		}
		m.tags = append(m.tags, tag)
		_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"error":{"code":3,"message":"execution reverted"}}`)
	default:
		_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"method not found"}}`)
	}
}

func newMockTracker(t *testing.T, heads ...string) (*PoolTracker, *rpcHeadMock) {
	t.Helper()
	mock := &rpcHeadMock{heads: heads}
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)
	client := ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
	return NewPoolTracker(&dexT1.Config{DexReservesResolver: "0x05Bd8269A20C472b148246De20E6852091BF16Ff"}, client), mock
}

func uncachedTestPool() entity.Pool {
	return entity.Pool{
		Address:     "0x0b1a513ee24972daef112bc777a5610d4325c9e7",
		Exchange:    string(valueobject.ExchangeFluidDexT1),
		Type:        dexT1.DexType,
		Reserves:    entity.PoolReserves{"0", "0"},
		StaticExtra: `{"dexReservesResolver":"0x05Bd8269A20C472b148246De20E6852091BF16Ff"}`,
		Tokens: []*entity.PoolToken{
			{Address: "0x7f39c581f595b53c5cb19bd0b3f8da6c935e2ca0", Swappable: true, Decimals: 18},
			{Address: "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", Swappable: true, Decimals: 18},
		},
	}
}

// Every read of a refresh must carry the eth_blockNumber height as its block tag — never "latest"
// and never the multicall's returned Solidity block.number (the L1 height on Arbitrum). Without
// head pinning the first aggregate goes out as "latest" and this fails.
func TestLazyTrackerPinsEveryReadToRPCHead(t *testing.T) {
	t.Parallel()
	const head = "0x1fb95771"
	tracker, mock := newMockTracker(t, head)

	_, err := tracker.GetNewPoolState(context.Background(), uncachedTestPool(), pool.GetNewPoolStateParams{})
	require.Error(t, err) // the mock refuses call data; this test pins the block tags, not decoding
	mock.mu.Lock()
	defer mock.mu.Unlock()
	require.Positive(t, mock.n, "refresh must read the RPC head")
	require.NotEmpty(t, mock.tags)
	for _, tag := range mock.tags {
		require.Equal(t, head, tag, "every read must be pinned to the RPC head")
	}
}

// A pinned refresh that fails (pruned/lagging block on some node) must rerun the whole refresh once
// at a fresh head. Without the retry loop there is no second head read and this fails.
func TestLazyTrackerRetriesOnceAtFreshHead(t *testing.T) {
	t.Parallel()
	tracker, mock := newMockTracker(t, "0x100", "0x200")

	_, err := tracker.GetNewPoolState(context.Background(), uncachedTestPool(), pool.GetNewPoolStateParams{})
	require.Error(t, err)
	mock.mu.Lock()
	defer mock.mu.Unlock()
	require.Equal(t, 2, mock.n, "exactly one retry at a fresh head")
	require.Contains(t, mock.tags, "0x100")
	require.Contains(t, mock.tags, "0x200")
	for _, tag := range mock.tags {
		require.Contains(t, []string{"0x100", "0x200"}, tag, "no unpinned reads on either attempt")
	}
}
