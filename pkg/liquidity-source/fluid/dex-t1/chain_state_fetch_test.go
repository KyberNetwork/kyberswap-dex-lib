package dexT1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/stretchr/testify/require"
)

// A failed liquidity sub-call leaves config0 = 0; Build must fail the pool closed instead of
// producing a ChainState that later divides by a zero exchange price.
func TestBuild_FailsClosedOnZeroConfig(t *testing.T) {
	t.Parallel()
	f := NewChainStateFetch()
	f.config1 = uint256.NewInt(1)
	f.pex.SupplyToken0ExchangePrice = uint256.NewInt(1)
	f.pex.BorrowToken0ExchangePrice = uint256.NewInt(1)
	f.pex.SupplyToken1ExchangePrice = uint256.NewInt(1)
	f.pex.BorrowToken1ExchangePrice = uint256.NewInt(1)
	f.timestamp = uint256.NewInt(1)
	// config0 left zero (failed read)
	_, err := f.Build(uint256.NewInt(3))
	require.Error(t, err, "zero config word must fail the refresh closed")
}

// Build no longer infers the module variant from the config word's decimals bits (they mean different
// things per variant); DetectModule owns that. Build leaves OldModule false for the caller to set.
func TestBuild_DoesNotInferModuleFromConfig(t *testing.T) {
	t.Parallel()
	cs := bscChainState(t, bscPool(t, bscFixture0))
	f := NewChainStateFetch()
	f.config0, f.config1 = cs.ConfigWord0, cs.ConfigWord1
	f.timestamp = uint256.NewInt(uint64(cs.Timestamp))
	f.pex.SupplyToken0ExchangePrice = cs.SupplyExPrice0
	f.pex.BorrowToken0ExchangePrice = cs.BorrowExPrice0
	f.pex.SupplyToken1ExchangePrice = cs.SupplyExPrice1
	f.pex.BorrowToken1ExchangePrice = cs.BorrowExPrice1
	built, err := f.Build(new(uint256.Int))
	require.NoError(t, err)
	require.False(t, built.OldModule, "module detection moved to the implementation probe (DetectModule)")
}

// detectModuleMock answers getSigsImplementation(operate) with an impl address and
// STORAGE_UPDATE_THRESHOLD with either a value (new module) or a revert (old module), counting calls.
func detectModuleMock(t *testing.T, threshold uint64, revert bool) (*ethrpc.Client, *int32) {
	t.Helper()
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if req.Method != "eth_call" {
			_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":"0x01"}`)
			return
		}
		atomic.AddInt32(&calls, 1)
		var call struct {
			Data  string `json:"data"`
			Input string `json:"input"`
		}
		require.NoError(t, json.Unmarshal(req.Params[0], &call))
		data := call.Input
		if data == "" {
			data = call.Data
		}
		switch {
		case strings.HasPrefix(data, "0xa5fcc8bc"): // getSigsImplementation(operate)
			_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":"0x`+strings.Repeat("0", 24)+`99e0794c749210d325969ad668a4d91407528c46"}`)
		case strings.HasPrefix(data, "0xb2bde0ea"): // STORAGE_UPDATE_THRESHOLD()
			if revert {
				_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"error":{"code":3,"message":"execution reverted"}}`)
			} else {
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":"0x%064x"}`, threshold)
			}
		default:
			_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":"0x`+strings.Repeat("0", 64)+`"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return ethrpc.New(srv.URL), &calls
}

// The module variant and threshold are read once per process per (client, Liquidity): the first
// detection costs two eth_calls (resolve operate impl, read the immutable), later ones cost none, and
// a different Liquidity deployment is fetched again. A valid immutable means the new module.
func TestDetectModule_NewModuleCachedPerLiquidity(t *testing.T) {
	t.Parallel()
	client, calls := detectModuleMock(t, 10, false)
	liq := "0x52aa899454998be5b000ad077a46bbe360f4e497"

	thr, old, err := DetectModule(context.Background(), client, liq, nil)
	require.NoError(t, err)
	require.Equal(t, uint64(10), thr)
	require.False(t, old)
	require.Equal(t, int32(2), atomic.LoadInt32(calls))

	thr, old, err = DetectModule(context.Background(), client, liq, nil)
	require.NoError(t, err)
	require.Equal(t, uint64(10), thr)
	require.False(t, old)
	require.Equal(t, int32(2), atomic.LoadInt32(calls), "second read must hit the process cache")

	_, _, err = DetectModule(context.Background(), client, "0x1111111111111111111111111111111111111111", nil)
	require.NoError(t, err)
	require.Equal(t, int32(4), atomic.LoadInt32(calls), "a different Liquidity deployment is fetched again")
}

// On the old module (bsc) the operate impl has no STORAGE_UPDATE_THRESHOLD immutable: the probe
// reverts (JSON-RPC code 3), which DetectModule reads as OldModule=true with the threshold left in the
// config word. The detection is cached like the new-module case. Without the revert branch this
// returns an error and the bsc refresh fails closed forever.
func TestDetectModule_OldModuleOnRevert(t *testing.T) {
	t.Parallel()
	client, calls := detectModuleMock(t, 0, true)
	liq := "0x52aa899454998be5b000ad077a46bbe360f4e497"

	thr, old, err := DetectModule(context.Background(), client, liq, nil)
	require.NoError(t, err)
	require.True(t, old, "a reverting STORAGE_UPDATE_THRESHOLD probe identifies the old module")
	require.Equal(t, uint64(0), thr)
	require.Equal(t, int32(2), atomic.LoadInt32(calls))

	_, old, err = DetectModule(context.Background(), client, liq, nil)
	require.NoError(t, err)
	require.True(t, old)
	require.Equal(t, int32(2), atomic.LoadInt32(calls), "old-module detection is cached too")
}
