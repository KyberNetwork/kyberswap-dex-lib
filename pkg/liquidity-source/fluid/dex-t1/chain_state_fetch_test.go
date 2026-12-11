package dexT1

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuild_DetectsOldModule(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture0))
	f := NewChainStateFetch()
	f.config0, f.config1 = cs.ConfigWord0, cs.ConfigWord1
	f.timestamp = big.NewInt(cs.Timestamp)
	f.pex.SupplyToken0ExchangePrice = cs.SupplyExPrice0
	f.pex.BorrowToken0ExchangePrice = cs.BorrowExPrice0
	f.pex.SupplyToken1ExchangePrice = cs.SupplyExPrice1
	f.pex.BorrowToken1ExchangePrice = cs.BorrowExPrice1
	built, err := f.Build(new(big.Int))
	require.NoError(t, err)
	assert.True(t, built.OldModule)
}

// A failed liquidity sub-call leaves config0 = 0; Build must fail the pool closed instead of
// producing a ChainState that later divides by a zero exchange price.
func TestBuild_FailsClosedOnZeroConfig(t *testing.T) {
	t.Parallel()
	f := NewChainStateFetch()
	f.config1 = big.NewInt(1)
	f.pex.SupplyToken0ExchangePrice = big.NewInt(1)
	f.pex.BorrowToken0ExchangePrice = big.NewInt(1)
	f.pex.SupplyToken1ExchangePrice = big.NewInt(1)
	f.pex.BorrowToken1ExchangePrice = big.NewInt(1)
	f.timestamp = big.NewInt(1)
	// config0 left zero (failed read)
	_, err := f.Build(big.NewInt(3))
	require.Error(t, err, "zero config word must fail the refresh closed")
}

// The threshold immutable is read once per process per (node, Liquidity): the first fetch costs
// two eth_calls (resolve operate impl, read the immutable), later refreshes cost none, and a
// different Liquidity deployment is fetched again.
func TestStorageUpdateThreshold_CachedPerLiquidity(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result := "0x1"
		if req.Method == "eth_call" {
			mu.Lock()
			calls++
			mu.Unlock()
			var call struct {
				Data string `json:"data"`
			}
			require.NoError(t, json.Unmarshal(req.Params[0], &call))
			result = "0x" + strings.Repeat("0", 63) + "a"   // STORAGE_UPDATE_THRESHOLD = 10
			if strings.HasPrefix(call.Data, "0xa5fcc8bc") { // getSigsImplementation(operate)
				result = "0x" + strings.Repeat("0", 24) + "99e0794c749210d325969ad668a4d91407528c46"
			}
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"` + result + `"}`))
	}))
	defer srv.Close()
	client := ethrpc.New(srv.URL)
	liq := "0x52aa899454998be5b000ad077a46bbe360f4e497"

	v, err := StorageUpdateThreshold(context.Background(), client, liq, nil)
	require.NoError(t, err)
	require.Equal(t, uint64(10), v)
	require.Equal(t, 2, calls)

	v, err = StorageUpdateThreshold(context.Background(), client, liq, nil)
	require.NoError(t, err)
	require.Equal(t, uint64(10), v)
	require.Equal(t, 2, calls, "second read must hit the process cache")

	_, err = StorageUpdateThreshold(context.Background(), client, "0x1111111111111111111111111111111111111111", nil)
	require.NoError(t, err)
	require.Equal(t, 4, calls, "a different Liquidity deployment is fetched again")
}
