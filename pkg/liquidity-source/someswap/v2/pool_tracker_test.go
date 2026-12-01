package someswapv2

import (
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/time/durationjson"
	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	v1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/someswap/v1"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

func newMockMulticallRPCServer(
	t *testing.T,
	blockNum uint64,
	callResults []struct {
		Success    bool
		ReturnData []byte
	},
) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		require.NoError(t, json.Unmarshal(body, &req))

		if req.Method == "eth_chainId" {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x8f"})
			return
		}

		packed, err := abi.Multicall3ABI.Methods[ethrpc.MethodTryBlockAndAggregate].Outputs.Pack(
			new(big.Int).SetUint64(blockNum),
			common.Hash{1},
			callResults,
		)
		require.NoError(t, err)

		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  hexutil.Encode(packed),
		})
	}))
}

func TestPoolTracker_GetNewPoolState_DynamicFeeErrorPreservesState(t *testing.T) {
	t.Parallel()

	reservesOut, err := v1.PairABI.Methods["getReserves"].Outputs.Pack(
		big.NewInt(1000),
		big.NewInt(2000),
	)
	require.NoError(t, err)
	maskOut, err := poolABI.Methods["moduleMask"].Outputs.Pack(uint8(3))
	require.NoError(t, err)
	userModule := common.HexToAddress("0x1111111111111111111111111111111111111111")
	userModOut, err := poolABI.Methods["userModule"].Outputs.Pack(userModule)
	require.NoError(t, err)

	rpcSrv := newMockMulticallRPCServer(t, 500, []struct {
		Success    bool
		ReturnData []byte
	}{
		{Success: true, ReturnData: reservesOut},
		{Success: true, ReturnData: maskOut},
		{Success: true, ReturnData: userModOut},
	})
	defer rpcSrv.Close()

	var failAPI atomic.Bool
	failAPI.Store(true)
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failAPI.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(DynamicFeeResponse{CurrentDynBps: 450000})
	}))
	defer apiSrv.Close()

	client := ethrpc.New(rpcSrv.URL).
		SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
	tracker := NewPoolTracker(&Config{
		DexId: DexType,
		HTTPConfig: HTTPConfig{
			BaseURL: apiSrv.URL,
			Timeout: durationjson.Duration{Duration: time.Second},
		},
	}, client)

	origExtra := `{"dynBps":123456,"mM":1,"uM":"0x0000000000000000000000000000000000000000"}`
	origPool := entity.Pool{
		Address:     "0x2222222222222222222222222222222222222222",
		Exchange:    DexType,
		Type:        DexType,
		Reserves:    entity.PoolReserves{"10", "20"},
		Extra:       origExtra,
		BlockNumber: 400,
	}

	// API failure must return an error and NOT wipe DynBps to 0 or advance BlockNumber.
	got, err := tracker.GetNewPoolState(context.Background(), origPool, pool.GetNewPoolStateParams{})
	require.Error(t, err)
	require.Equal(t, origExtra, got.Extra)
	require.Equal(t, uint64(400), got.BlockNumber)
	require.Equal(t, entity.PoolReserves{"10", "20"}, got.Reserves)

	// Once the dynamic-fee API recovers, state updates normally with the live DynBps.
	failAPI.Store(false)
	updated, err := tracker.GetNewPoolState(context.Background(), origPool, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.Equal(t, uint64(500), updated.BlockNumber)
	require.Equal(t, entity.PoolReserves{"1000", "2000"}, updated.Reserves)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(updated.Extra), &extra))
	require.Equal(t, uint32(450000), extra.DynBps)
	require.Equal(t, uint8(3), extra.ModuleMask)
	require.Equal(t, userModule, extra.UserModule)
}
