package dexT1

import (
	"context"
	"encoding/hex"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var listMulticallABI = func() abi.ABI {
	a, err := abi.JSON(strings.NewReader(`[
{"name":"aggregate","type":"function","inputs":[{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],"outputs":[{"name":"blockNumber","type":"uint256"},{"name":"returnData","type":"bytes[]"}]},
{"name":"tryAggregate","type":"function","inputs":[{"name":"requireSuccess","type":"bool"},{"name":"calls","type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"callData","type":"bytes"}]}],"outputs":[{"name":"returnData","type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]}]`))
	if err != nil {
		panic(err)
	}
	return a
}()

// One pool's constantsView reverts: the listing must log and skip that pool, not fail. The mock
// node makes multicall3.aggregate revert when the bad pool is inside (as the real contract does),
// so the pre-fix Aggregate-based listing fails this test.
func TestGetNewPools_SkipsPoolWithRevertingConstants(t *testing.T) {
	t.Parallel()
	var (
		multicall = common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11")
		resolver  = common.HexToAddress("0x0000000000000000000000000000000000000001")
		goodPool  = common.HexToAddress("0x000000000000000000000000000000000000000a")
		badPool   = common.HexToAddress("0x000000000000000000000000000000000000000b")
		token0    = common.HexToAddress("0x00000000000000000000000000000000000000c0")
		token1    = common.HexToAddress("0x00000000000000000000000000000000000000c1")
	)
	zero := func() *big.Int { return new(big.Int) }
	limits := DexLimits{
		WithdrawableToken0: TokenLimit{Available: zero(), ExpandsTo: zero(), ExpandDuration: zero()},
		WithdrawableToken1: TokenLimit{Available: zero(), ExpandsTo: zero(), ExpandDuration: zero()},
		BorrowableToken0:   TokenLimit{Available: zero(), ExpandsTo: zero(), ExpandDuration: zero()},
		BorrowableToken1:   TokenLimit{Available: zero(), ExpandsTo: zero(), ExpandDuration: zero()},
	}
	col := CollateralReserves{Token0RealReserves: zero(), Token1RealReserves: zero(),
		Token0ImaginaryReserves: zero(), Token1ImaginaryReserves: zero()}
	debt := DebtReserves{Token0Debt: zero(), Token1Debt: zero(),
		Token0RealReserves: zero(), Token1RealReserves: zero(),
		Token0ImaginaryReserves: zero(), Token1ImaginaryReserves: zero()}
	pools := []PoolWithReserves{
		{PoolAddress: goodPool, Token0Address: token0, Token1Address: token1, Fee: big.NewInt(100),
			CenterPrice: big.NewInt(1), CollateralReserves: col, DebtReserves: debt, Limits: limits},
		{PoolAddress: badPool, Token0Address: token0, Token1Address: token1, Fee: big.NewInt(100),
			CenterPrice: big.NewInt(1), CollateralReserves: col, DebtReserves: debt, Limits: limits},
	}
	resolverRet, err := DexReservesResolverABI.Methods[DRRMethodGetAllPoolsReservesAdjusted].Outputs.Pack(pools)
	require.NoError(t, err)
	cv := constantViews{DexId: big.NewInt(1), Liquidity: common.HexToAddress("0x52aa899454998be5b000ad077a46bbe360f4e497"),
		Token0: token0, Token1: token1, OracleMapping: zero()}
	constantsRet, err := DexT1PoolABI.Methods[PoolMethodConstantsView].Outputs.Pack(cv)
	require.NoError(t, err)
	decimalsRet, err := erc20.Methods[TokenMethodDecimals].Outputs.Pack(uint8(18))
	require.NoError(t, err)

	direct := func(to common.Address, data []byte) ([]byte, bool) {
		switch to {
		case resolver:
			return resolverRet, true
		case token0, token1:
			return decimalsRet, true
		case goodPool:
			return constantsRet, true
		case badPool:
			return nil, false
		}
		return nil, false
	}
	answer := func(to common.Address, data []byte) (string, bool) {
		if to != multicall || len(data) < 4 {
			ret, ok := direct(to, data)
			return "0x" + hex.EncodeToString(ret), ok
		}
		switch string(data[:4]) {
		case string(listMulticallABI.Methods["aggregate"].ID):
			args, err := listMulticallABI.Methods["aggregate"].Inputs.Unpack(data[4:])
			require.NoError(t, err)
			var rets [][]byte
			for _, c := range args[0].([]struct {
				Target   common.Address `json:"target"`
				CallData []byte         `json:"callData"`
			}) {
				ret, ok := direct(c.Target, c.CallData)
				if !ok {
					return "", false // multicall3.aggregate reverts when any sub-call reverts
				}
				rets = append(rets, ret)
			}
			out, err := listMulticallABI.Methods["aggregate"].Outputs.Pack(big.NewInt(1), rets)
			require.NoError(t, err)
			return "0x" + hex.EncodeToString(out), true
		case string(listMulticallABI.Methods["tryAggregate"].ID):
			args, err := listMulticallABI.Methods["tryAggregate"].Inputs.Unpack(data[4:])
			require.NoError(t, err)
			type result struct {
				Success    bool
				ReturnData []byte
			}
			var results []result
			for _, c := range args[1].([]struct {
				Target   common.Address `json:"target"`
				CallData []byte         `json:"callData"`
			}) {
				ret, ok := direct(c.Target, c.CallData)
				results = append(results, result{Success: ok, ReturnData: ret})
			}
			out, err := listMulticallABI.Methods["tryAggregate"].Outputs.Pack(results)
			require.NoError(t, err)
			return "0x" + hex.EncodeToString(out), true
		}
		return "", false
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		handle := func(req map[string]any) map[string]any {
			res := map[string]any{"jsonrpc": "2.0", "id": req["id"]}
			if req["method"] != "eth_call" {
				res["result"] = "0x1"
				return res
			}
			params, _ := req["params"].([]any)
			p, _ := params[0].(map[string]any)
			d, _ := p["data"].(string)
			if d == "" {
				d, _ = p["input"].(string)
			}
			raw, _ := hex.DecodeString(strings.TrimPrefix(d, "0x"))
			to := common.HexToAddress(p["to"].(string))
			out, ok := answer(to, raw)
			if !ok {
				res["error"] = map[string]any{"code": 3, "message": "execution reverted"}
				return res
			}
			res["result"] = out
			return res
		}
		var batch []map[string]any
		if json.Unmarshal(body, &batch) == nil {
			outs := make([]map[string]any, 0, len(batch))
			for _, q := range batch {
				outs = append(outs, handle(q))
			}
			_ = json.NewEncoder(w).Encode(outs)
			return
		}
		var single map[string]any
		_ = json.Unmarshal(body, &single)
		_ = json.NewEncoder(w).Encode(handle(single))
	}))
	t.Cleanup(srv.Close)

	client := ethrpc.New(srv.URL).SetMulticallContract(multicall)
	u := NewPoolsListUpdater(&Config{DexReservesResolver: resolver.Hex(), ChainID: valueobject.ChainIDEthereum}, client)
	got, meta, err := u.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, strings.ToLower(goodPool.Hex()), got[0].Address)
	var m Metadata
	require.NoError(t, json.Unmarshal(meta, &m))
	require.Equal(t, 2, m.LastSyncPoolsLength)
}
