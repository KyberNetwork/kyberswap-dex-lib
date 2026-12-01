package fraxswap

import (
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

func TestReserveAfterTwammOutput_UnpackAndTrack(t *testing.T) {
	t.Parallel()

	packedTwamm, err := pairABI.Methods[poolMethodGetReserveAfterTwamm].Outputs.Pack(
		big.NewInt(1111),
		big.NewInt(2222),
		big.NewInt(1700000123),
		big.NewInt(333),
		big.NewInt(444),
	)
	require.NoError(t, err)

	var unpacked ReserveAfterTwammOutput
	err = pairABI.UnpackIntoInterface(&unpacked, poolMethodGetReserveAfterTwamm, packedTwamm)
	require.NoError(t, err)
	require.Equal(t, big.NewInt(1111), unpacked.Reserve0)
	require.Equal(t, big.NewInt(2222), unpacked.Reserve1)
	require.Equal(t, big.NewInt(1700000123), unpacked.LastVirtualOrderTimestamp)
	require.Equal(t, big.NewInt(333), unpacked.TwammReserve0)
	require.Equal(t, big.NewInt(444), unpacked.TwammReserve1)

	packedFee, err := pairABI.Methods[poolMethodFee].Outputs.Pack(big.NewInt(9997))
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
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x1"})
			return
		}

		results := []struct {
			Success    bool
			ReturnData []byte
		}{
			{Success: true, ReturnData: packedTwamm},
			{Success: true, ReturnData: packedFee},
		}
		packedResp, packErr := abi.Multicall3ABI.Methods[ethrpc.MethodTryBlockAndAggregate].Outputs.Pack(
			big.NewInt(9001),
			common.Hash{2},
			results,
		)
		require.NoError(t, packErr)

		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  hexutil.Encode(packedResp),
		})
	}))
	defer rpcSrv.Close()

	client := ethrpc.New(rpcSrv.URL).
		SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))
	tracker := NewPoolTracker(client)

	updated, err := tracker.GetNewPoolState(context.Background(), entity.Pool{
		Address:  "0xb467d2f040944f2dbdff34c4454bd6a1fba0d828",
		Exchange: "fraxswap",
		Type:     DexTypeFraxswap,
	}, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.Equal(t, uint64(9001), updated.BlockNumber)
	require.Equal(t, entity.PoolReserves{"1111", "2222"}, updated.Reserves)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(updated.Extra), &extra))
	require.Equal(t, big.NewInt(1111), extra.Reserve0)
	require.Equal(t, big.NewInt(2222), extra.Reserve1)
	require.Equal(t, big.NewInt(9997), extra.Fee)
}
