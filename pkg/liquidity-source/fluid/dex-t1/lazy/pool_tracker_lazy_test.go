package lazy

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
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

// The batch consumer may hand applyResult an aggregate's Solidity block.number (the L1 height on
// Arbitrum). With constants uncached the closure must rerun the whole refresh at a fresh RPC head,
// never pin follow-up reads to the passed height. Without the fix the second aggregate is pinned to
// the passed L1 height and no RPC head is read, so this fails.
func TestLazyApplyResultRerunsUncachedRefreshAtRPCHead(t *testing.T) {
	t.Parallel()
	const head = "0x1fb95771"
	tracker, mock := newMockTracker(t, head)

	_, applyResult, err := tracker.LazyNewPoolState(context.Background(), uncachedTestPool(), pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	l1Height := big.NewInt(26604321) // Solidity block.number on Arbitrum, not an L2 RPC height
	_, err = applyResult(l1Height)
	require.Error(t, err) // the mock refuses call data; this test pins the block tags, not decoding
	mock.mu.Lock()
	defer mock.mu.Unlock()
	require.Positive(t, mock.n, "uncached applyResult must read the RPC head")
	require.NotEmpty(t, mock.tags)
	for _, tag := range mock.tags {
		require.Equal(t, head, tag, "follow-up reads must never use the passed Solidity height")
	}
}

// With constants cached the closure builds from the batch results at the passed batch height: no
// extra RPC round trip. When no call delivered a result the refresh fails closed at the batch
// completeness guard before Build. This pins the one-round-trip steady state.
func TestLazyApplyResultCachedConstantsAddsNoRoundTrip(t *testing.T) {
	t.Parallel()
	tracker, mock := newMockTracker(t, "0x1fb95771")
	p := uncachedTestPool()
	se := dexT1.StaticExtra{
		DexReservesResolver: "0x05Bd8269A20C472b148246De20E6852091BF16Ff",
		Constants:           &dexT1.PoolConstants{Liquidity: "0x52aa899454998be5b000ad077a46bbe360f4e497"},
	}
	b, err := json.Marshal(&se)
	require.NoError(t, err)
	p.StaticExtra = string(b)

	_, applyResult, err := tracker.LazyNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	_, err = applyResult(big.NewInt(532114665))
	require.ErrorIs(t, err, dexT1.ErrLazyBatchIncomplete) // no batch call delivered a result
	mock.mu.Lock()
	defer mock.mu.Unlock()
	require.Zero(t, mock.n)
	require.Empty(t, mock.tags)
}

// The batch consumer dispatches each call independently and keeps going when one fails, leaving that
// call's pre-allocated output at zero. Here every call delivers a result except the pool's
// dexVariables2 read; applyResult must fail closed rather than build a pool from the zero word (which
// silently zeroes the fee, disables collateral/debt and clears the pause flag). Without the fix
// applyResult returns a corrupt pool with no error and this fails.
func TestLazyApplyResultFailsClosedOnFailedBatchCall(t *testing.T) {
	t.Parallel()
	tracker, _ := newMockTracker(t, "0x1fb95771")
	p := uncachedTestPool()
	se := dexT1.StaticExtra{
		DexReservesResolver: "0x05Bd8269A20C472b148246De20E6852091BF16Ff",
		Constants: &dexT1.PoolConstants{
			Liquidity: "0x52aa899454998be5b000ad077a46bbe360f4e497",
			Token0:    "0x7f39c581f595b53c5cb19bd0b3f8da6c935e2ca0",
			Token1:    "0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
		},
	}
	b, err := json.Marshal(&se)
	require.NoError(t, err)
	p.StaticExtra = string(b)

	req, applyResult, err := tracker.LazyNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)

	lr := req.(*pool.LazyRequest)
	unpacks := lr.GetUnpacks()
	for i := range unpacks {
		call := lr.GetEthRpcCall(i)
		if call.Method == dexT1.SRMethodReadFromStorage && strings.EqualFold(call.Target, p.Address) &&
			call.Params[0] == common.HexToHash("0x1") {
			require.Error(t, unpacks[i](nil)) // failed eth_call: the consumer's result stays nil
			continue
		}
		require.NoError(t, unpacks[i](minimalResult(call)))
	}

	_, err = applyResult(big.NewInt(532114665))
	require.ErrorIs(t, err, dexT1.ErrLazyBatchIncomplete)
}

// minimalResult encodes a call's static outputs as all-1 words (every uint256 field decodes to 1),
// standing in for a node that returned data for the call. Only static uint256 / tuple-of-uint256
// outputs occur in this batch.
func minimalResult(call *ethrpc.Call) []byte {
	words := 0
	for _, out := range call.ABI.Methods[call.Method].Outputs {
		words += resultWords(out)
	}
	b := make([]byte, words*32)
	for i := 0; i < words; i++ {
		b[i*32+31] = 1
	}
	return b
}

func resultWords(arg abi.Argument) int {
	if arg.Type.T == abi.TupleTy {
		n := 0
		for _, e := range arg.Type.TupleElems {
			n += resultWords(abi.Argument{Type: *e})
		}
		return n
	}
	return 1
}
