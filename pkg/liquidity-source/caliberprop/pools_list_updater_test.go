package caliberprop

import (
	"encoding/binary"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

const (
	testContract0 = "0x74dEc7Df10f026884C757445671b9E5137cE36e5"
	testContract1 = "0x5eBcee186821704aEAC480D51B539bA4eDE1fDF9"
)

var testPairID = common.HexToHash("0x597d4c936d4b304d47844c54cc4eed1f042014635de80863bf270021fd67e9b3")

// fakeRPC lists the same single pair on every contract and records the offset each one was asked for.
func fakeRPC(t *testing.T, offsets map[common.Address]int64) *ethrpc.Client {
	t.Helper()
	type request struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params []json.RawMessage
	}
	method := caliberABI.Methods[methodGetAllPairIds]
	answer := func(req request) map[string]any {
		result := common.BigToHash(big.NewInt(1)).Hex() // any storage slot
		if req.Method == "eth_call" {
			var call struct {
				To          common.Address
				Data, Input hexutil.Bytes
			}
			assert.NoError(t, json.Unmarshal(req.Params[0], &call))
			args, err := method.Inputs.Unpack(append(call.Input, call.Data...)[4:])
			assert.NoError(t, err)
			start := args[0].(*big.Int).Int64()
			offsets[call.To] = start
			var ids [][32]byte
			if start == 0 {
				ids = append(ids, testPairID)
			}
			out, err := method.Outputs.Pack(ids)
			assert.NoError(t, err)
			result = hexutil.Encode(out)
		}
		return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&raw))
		w.Header().Set("content-type", "application/json")
		var batch []request
		if json.Unmarshal(raw, &batch) == nil {
			res := make([]map[string]any, len(batch))
			for i := range batch {
				res[i] = answer(batch[i])
			}
			assert.NoError(t, json.NewEncoder(w).Encode(res))
			return
		}
		var req request
		assert.NoError(t, json.Unmarshal(raw, &req))
		assert.NoError(t, json.NewEncoder(w).Encode(answer(req)))
	}))
	t.Cleanup(server.Close)
	return ethrpc.New(server.URL)
}

func TestPoolsListUpdater_MultipleAddresses(t *testing.T) {
	t.Parallel()
	offsets := map[common.Address]int64{}
	lister, err := NewPoolsListUpdater(&Config{DexID: DexType, Address: testContract0,
		Addresses: []string{testContract1}}, fakeRPC(t, offsets))
	require.NoError(t, err)

	pools, metadata, err := lister.GetNewPools(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 2)
	// The same pair id on two contracts must stay two pools, each bound to its own contract.
	assert.NotEqual(t, pools[0].Address, pools[1].Address)
	for i, contract := range []string{testContract0, testContract1} {
		assertBoundTo(t, pools[i], contract)
	}

	pools, _, err = lister.GetNewPools(t.Context(), metadata)
	require.NoError(t, err)
	assert.Empty(t, pools)
	assert.Equal(t, map[common.Address]int64{
		common.HexToAddress(testContract0): 1, common.HexToAddress(testContract1): 1}, offsets)
}

// A cursor persisted by the single-address lister resumes the first contract and starts new ones at 0.
func TestPoolsListUpdater_LegacyCursor(t *testing.T) {
	t.Parallel()
	offsets := map[common.Address]int64{}
	lister, err := NewPoolsListUpdater(&Config{DexID: DexType,
		Addresses: []string{testContract0, testContract1}}, fakeRPC(t, offsets))
	require.NoError(t, err)

	pools, _, err := lister.GetNewPools(t.Context(), binary.BigEndian.AppendUint16(nil, 2))
	require.NoError(t, err)
	require.Len(t, pools, 1)
	assertBoundTo(t, pools[0], testContract1)
	assert.Equal(t, map[common.Address]int64{
		common.HexToAddress(testContract0): 2, common.HexToAddress(testContract1): 0}, offsets)
}

func TestNewPoolsListUpdater_DeduplicatesAddresses(t *testing.T) {
	l, err := NewPoolsListUpdater(&Config{Address: testContract0,
		Addresses: []string{"0x" + strings.ToUpper(testContract0[2:]), testContract1}}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{testContract0, testContract1}, l.addresses)
}

func TestNewPoolsListUpdater_InvalidConfig(t *testing.T) {
	t.Parallel()
	for _, cfg := range []Config{{}, {Address: "0x1234"}, {Address: testContract0, Addresses: []string{"nope"}}} {
		_, err := NewPoolsListUpdater(&cfg, nil)
		assert.Error(t, err, "%+v", cfg)
	}
}

func assertBoundTo(t *testing.T, p entity.Pool, contract string) {
	t.Helper()
	var staticExtra StaticExtra
	require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &staticExtra))
	assert.Equal(t, contract, staticExtra.Address)
	id := common.HexToHash(p.Address)
	for i, xor := range common.HexToAddress(contract) {
		id[i] ^= xor
	}
	assert.Equal(t, testPairID, id)
}
