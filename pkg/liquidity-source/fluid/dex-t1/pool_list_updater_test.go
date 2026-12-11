package dexT1

import (
	"context"
	"encoding/hex"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestPoolListUpdater(t *testing.T) {
	t.Parallel()
	_ = logger.SetLogLevel("debug")

	if os.Getenv("CI") != "" {
		t.Skip()
	}

	var (
		pools            []entity.Pool
		metadataBytes, _ = json.Marshal(map[string]any{})
		err              error

		config = Config{
			DexReservesResolver: "0xC93876C0EEd99645DD53937b25433e311881A27C",
		}
	)

	// Setup RPC server
	rpcClient := ethrpc.New("https://ethereum-rpc.kyberswap.com")
	rpcClient.SetMulticallContract(common.HexToAddress("0x5ba1e12693dc8f9c48aad8770482f4739beed696"))

	pu := NewPoolsListUpdater(&config, rpcClient)
	require.NotNil(t, pu)

	pools, _, err = pu.GetNewPools(context.Background(), metadataBytes)
	require.NoError(t, err)
	require.True(t, len(pools) >= 1)

	var gotStatic StaticExtra
	require.NoError(t, json.Unmarshal([]byte(pools[0].StaticExtra), &gotStatic))
	require.NotNil(t, gotStatic.Constants)
	require.Equal(t, "0x52aa899454998be5b000ad077a46bbe360f4e497", gotStatic.Constants.Liquidity)
	require.NotEmpty(t, gotStatic.Constants.SupplyToken0Slot)

	staticExtraBytes, _ := json.Marshal(&StaticExtra{
		DexReservesResolver: config.DexReservesResolver,
		HasNative:           true,
		Constants:           gotStatic.Constants,
	})

	expectedPool0 := entity.Pool{
		Address:  "0x0b1a513ee24972daef112bc777a5610d4325c9e7",
		Exchange: "fluid-dex-t1",
		Type:     "fluid-dex-t1",
		Reserves: pools[0].Reserves,
		Tokens: []*entity.PoolToken{
			{
				Address:   strings.ToLower("0x7f39C581F595B53c5cb19bD0b3f8dA6c935E2Ca0"),
				Swappable: true,
				Decimals:  18,
			},
			{
				Address:   "",
				Swappable: true,
				Decimals:  18,
			},
		},
		SwapFee: 0.01,

		Extra:       pools[0].Extra,
		StaticExtra: string(staticExtraBytes),
	}

	require.Equal(t, expectedPool0, pools[0])

	var extra PoolExtra
	err = json.Unmarshal([]byte(pools[0].Extra), &extra)
	require.NoError(t, err)

	require.NotEqual(t, "0", pools[0].Reserves[0], "Reserve should not be zero")
	require.NotEqual(t, "0", pools[0].Reserves[1], "Reserve should not be zero")

	require.True(t, extra.CollateralReserves.Token0RealReserves.Sign() > 0)
	require.True(t, extra.CollateralReserves.Token1RealReserves.Sign() > 0)
	require.True(t, extra.CollateralReserves.Token0ImaginaryReserves.Sign() > 0)
	require.True(t, extra.CollateralReserves.Token1ImaginaryReserves.Sign() > 0)
	require.True(t, extra.DebtReserves.Token0Debt.Sign() > 0)
	require.True(t, extra.DebtReserves.Token1Debt.Sign() > 0)
	require.True(t, extra.DebtReserves.Token0RealReserves.Sign() > 0)
	require.True(t, extra.DebtReserves.Token1RealReserves.Sign() > 0)
	require.True(t, extra.DebtReserves.Token0ImaginaryReserves.Sign() > 0)
	require.True(t, extra.DebtReserves.Token1ImaginaryReserves.Sign() > 0)
	require.True(t, extra.CenterPrice.Sign() > 0)

	// Log all pools
	// for i, pool := range pools {
	// 	jsonEncoded, _ := json.MarshalIndent(pool, "", "  ")
	// 	t.Logf("Pool %d: %s\n", i, string(jsonEncoded))
	// }

}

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
