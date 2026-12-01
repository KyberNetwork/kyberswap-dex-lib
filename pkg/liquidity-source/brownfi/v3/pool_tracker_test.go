package brownfiv3

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/kutils"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestPoolTracker_PythFetchErrorLogsStatusAndTruncatedBody(t *testing.T) {
	t.Parallel()

	longBody := "HTTP error! status: 429 " + strings.Repeat("cloudflare ", 60)
	pythSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(longBody))
	}))
	defer pythSrv.Close()

	reservesOut, err := brownFiV3PairABI.Methods[pairMethodGetReserves].Outputs.Pack(
		big.NewInt(1000),
		big.NewInt(2000),
		uint32(1700000000),
	)
	require.NoError(t, err)
	cfgOut, err := brownFiV3PairConfigABI.Methods[pairConfigMethodGetConfig].Outputs.Pack(PairConfigResult{
		KB: big.NewInt(1),
		KQ: big.NewInt(1),
	})
	require.NoError(t, err)
	ammOut, err := brownFiV3FactoryABI.Methods[factoryMethodGetAmmPrice].Outputs.Pack(big.NewInt(0))
	require.NoError(t, err)
	feeOut, err := brownFiV3OracleABI.Methods[oracleMethodGetUpdateFee].Outputs.Pack(big.NewInt(1))
	require.NoError(t, err)
	balOut, err := abi.Multicall3ABI.Methods[abi.Multicall3GetEthBalance].Outputs.Pack(big.NewInt(1e18))
	require.NoError(t, err)
	pausedOut, err := brownFiV3FactoryABI.Methods[factoryMethodIsPaused].Outputs.Pack(false)
	require.NoError(t, err)

	rpcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		require.NoError(t, json.Unmarshal(body, &req))
		if req.Method == "eth_chainId" {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x2105"})
			return
		}
		results := []struct {
			Success    bool
			ReturnData []byte
		}{
			{Success: true, ReturnData: reservesOut},
			{Success: true, ReturnData: cfgOut},
			{Success: true, ReturnData: ammOut},
			{Success: true, ReturnData: feeOut},
			{Success: true, ReturnData: balOut},
			{Success: true, ReturnData: pausedOut},
		}
		packed, packErr := abi.Multicall3ABI.Methods[ethrpc.MethodTryBlockAndAggregate].Outputs.Pack(
			big.NewInt(12345),
			common.Hash{1},
			results,
		)
		require.NoError(t, packErr)
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": hexutil.Encode(packed)})
	}))
	defer rpcSrv.Close()

	cfg := &Config{
		DexID:          DexType,
		ChainID:        valueobject.ChainIDBase,
		FactoryAddress: "0x1111111111111111111111111111111111111111",
		Multicall3:     "0xcA11bde05977b3631167028862bE2a173976CA11",
	}
	cfg.Pyth.Urls = []string{pythSrv.URL}
	cfg.Pyth.HttpCfg = kutils.HttpCfg{}

	tracker, err := NewPoolTracker(cfg, ethrpc.New(rpcSrv.URL).SetMulticallContract(common.HexToAddress(cfg.Multicall3)))
	require.NoError(t, err)

	var logBuf bytes.Buffer
	ctx := zerolog.New(&logBuf).WithContext(context.Background())

	staticExtra, err := json.Marshal(StaticExtra{
		PriceOracle: "0x2222222222222222222222222222222222222222",
		PairConfig:  "0x3333333333333333333333333333333333333333",
		LastUpdated: time.Now().Unix(),
	})
	require.NoError(t, err)

	_, err = tracker.GetNewPoolState(ctx, entity.Pool{
		Address:  "0x4444444444444444444444444444444444444444",
		Exchange: DexType,
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: "0x0000000000000000000000000000000000000001"},
			{Address: "0x0000000000000000000000000000000000000002"},
		},
		StaticExtra: string(staticExtra),
		Extra:       `{"pt":1}`,
	}, pool.GetNewPoolStateParams{})
	require.NoError(t, err)

	logged := logBuf.String()
	require.NotContains(t, logged, "marshaling error")
	require.Contains(t, logged, `"status_code":500`)
	require.Contains(t, logged, `"resp_body":"HTTP error! status: 429`)
	require.Contains(t, logged, `"message":"fail to fetch price feeds"`)
}
