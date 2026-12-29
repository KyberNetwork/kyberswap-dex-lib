package fxdx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	gethabi "github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// feeUtilsAggregateABI is the Multicall3 aggregate the ethrpc client batches the reader's two calls into.
const feeUtilsAggregateABI = `[{"name":"aggregate","type":"function","stateMutability":"nonpayable",
"inputs":[{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},
{"name":"callData","type":"bytes"}]}],"outputs":[{"name":"blockNumber","type":"uint256"},
{"name":"returnData","type":"bytes[]"}]}]`

// optimismFeeUtils is the FeeUtilsV2 of the optimism vault 0x10235996C4DAbCE8430a71Cbc06571bd475A1d0C. Its
// whitelist has mixed relativePnlLists lengths [6,6,0,0,6,6], so getStates packs 5 + 3*n ints per token.
const optimismFeeUtils = "0xaA2D82bec65FCb902Fa85A31233a7579CF75A34b"

var optimismWhitelist = []string{
	"0x68f180fcce6836688e9084f035309e29bf0a2095", // WBTC, 6 tiers
	"0xd158b0f013230659098e58b66b602dff8f7ff120", // WETH, 6 tiers
	"0x7f5c764cbc14f9669b88837ca1490cca17c31607", // USDC, 0 tiers
	"0x94b008aa00579c1307b0ef2c499ad98a8ce58e58", // USDT, 0 tiers
	"0xdc6ff44d5d932cbd77b52e5612ba0529dc6226f1", // WLD, 6 tiers
	"0x4200000000000000000000000000000000000042", // OP, 6 tiers
}

// feeUtilsChain answers the reader's multicall: isInitialized() = true and getStates(tokens) = the real output
// captured from optimism at block 160560000 (testdata). Every other selector is an error, as a wrong call would be.
type feeUtilsChain struct {
	t            *testing.T
	getStatesRaw []byte
	url          string
}

func newFeeUtilsChain(t *testing.T) *feeUtilsChain {
	t.Helper()
	raw, err := os.ReadFile("testdata/feeutils_getstates_optimism_160560000.hex")
	require.NoError(t, err)
	c := &feeUtilsChain{t: t, getStatesRaw: common.FromHex(strings.TrimSpace(string(raw)))}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	c.url = srv.URL
	return c
}

var _ http.Handler = (*feeUtilsChain)(nil)

func (c *feeUtilsChain) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		ID     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	var result any
	err := json.Unmarshal(body, &req)
	switch {
	case err != nil || req.Method != "eth_call" || len(req.Params) < 2:
		err = errors.New("only eth_call")
	default:
		var call struct {
			Input string `json:"input"`
		}
		if err = json.Unmarshal(req.Params[0], &call); err == nil {
			result, err = c.aggregate(common.FromHex(call.Input))
		}
	}
	resp := map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}
	if err != nil {
		resp["error"] = map[string]any{"code": -32000, "message": err.Error()}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (c *feeUtilsChain) aggregate(data []byte) (any, error) {
	mc, err := gethabi.JSON(strings.NewReader(feeUtilsAggregateABI))
	if err != nil {
		return nil, err
	}
	if len(data) < 4 || !bytes.Equal(data[:4], mc.Methods["aggregate"].ID) {
		return nil, errors.New("not an aggregate")
	}
	args, err := mc.Methods["aggregate"].Inputs.Unpack(data[4:])
	if err != nil {
		return nil, err
	}
	calls, ok := args[0].([]struct {
		Target   common.Address `json:"target"`
		CallData []byte         `json:"callData"`
	})
	if !ok {
		return nil, errors.New("not calls")
	}
	returnData := make([][]byte, len(calls))
	for i, call := range calls {
		if call.Target != common.HexToAddress(optimismFeeUtils) {
			return nil, errors.New("unexpected target")
		}
		switch {
		case bytes.Equal(call.CallData[:4], feeUtilsABI.Methods[feeUtilsV2IsInitialized].ID):
			returnData[i], err = feeUtilsABI.Methods[feeUtilsV2IsInitialized].Outputs.Pack(true)
		case bytes.Equal(call.CallData[:4], feeUtilsABI.Methods[feeUtilsV2MethodGetStates].ID):
			returnData[i] = c.getStatesRaw
		default:
			return nil, errors.New("unexpected selector")
		}
		if err != nil {
			return nil, err
		}
	}
	out, err := mc.Methods["aggregate"].Outputs.Pack(big.NewInt(160560000), returnData)
	if err != nil {
		return nil, err
	}
	return hexutil.Encode(out), nil
}

// The reader must walk getStates' per-token block of 5 + 3*n ints (n = relativePnlLists length at index+4), not
// read every token from the first block. On optimism USDT/USDC have 0 tiers and swap 1 / tax 5, while WBTC/WETH/
// WLD/OP have 6 tiers and swap 25 / tax 25; the unfixed reader gives every token WBTC's 25/25.
func TestFeeUtilsV2ReaderMixedTierCounts(t *testing.T) {
	t.Parallel()
	c := newFeeUtilsChain(t)
	client := ethrpc.New(c.url).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
	vault := &Vault{FeeUtils: common.HexToAddress(optimismFeeUtils), WhitelistedTokens: optimismWhitelist}

	feeUtils, err := NewFeeUtilsV2Reader(client).Read(context.Background(), vault)
	require.NoError(t, err)
	assert.True(t, feeUtils.IsInitialized)

	want := map[string][2]int64{ // token -> {swap, tax}
		"0x68f180fcce6836688e9084f035309e29bf0a2095": {25, 25}, // WBTC
		"0xd158b0f013230659098e58b66b602dff8f7ff120": {25, 25}, // WETH
		"0x7f5c764cbc14f9669b88837ca1490cca17c31607": {1, 5},   // USDC
		"0x94b008aa00579c1307b0ef2c499ad98a8ce58e58": {1, 5},   // USDT
		"0xdc6ff44d5d932cbd77b52e5612ba0529dc6226f1": {25, 25}, // WLD
		"0x4200000000000000000000000000000000000042": {25, 25}, // OP
	}
	for token, st := range want {
		assert.Equal(t, uint256.NewInt(uint64(st[0])), feeUtils.SwapFeeBasisPoints[token], "swap %s", token)
		assert.Equal(t, uint256.NewInt(uint64(st[1])), feeUtils.TaxBasisPoints[token], "tax %s", token)
	}
}
