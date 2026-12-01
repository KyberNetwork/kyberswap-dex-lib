package liquidityparty

import (
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

func fiveTokens() []*entity.PoolToken {
	return []*entity.PoolToken{
		{Address: "0x0000000000000000000000000000000000000001", Swappable: true},
		{Address: "0x0000000000000000000000000000000000000002", Swappable: true},
		{Address: "0x0000000000000000000000000000000000000003", Swappable: true},
		{Address: "0x0000000000000000000000000000000000000004", Swappable: true},
		{Address: "0x0000000000000000000000000000000000000005", Swappable: true},
	}
}

func packSnapshot(t *testing.T, s PoolStateSnapshotRPC) []byte {
	t.Helper()
	b, err := partyInfoABI.Methods[infoMethodFetchPoolState].Outputs.Pack(s)
	require.NoError(t, err)
	return b
}

func newPartyMockRPC(t *testing.T, snap PoolStateSnapshotRPC, killed bool, blockNum uint64) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var rpcCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var req struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		require.NoError(t, json.Unmarshal(body, &req))

		if req.Method == "eth_chainId" {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": "0x1"})
			return
		}
		rpcCalls.Add(1)

		var callArg struct {
			Data  string `json:"data"`
			Input string `json:"input"`
		}
		require.NoError(t, json.Unmarshal(req.Params[0], &callArg))
		rawHex := callArg.Input
		if rawHex == "" {
			rawHex = callArg.Data
		}
		callBytes := common.FromHex(rawHex)
		method, err := abi.Multicall3ABI.MethodById(callBytes[:4])
		require.NoError(t, err)

		snapData := packSnapshot(t, snap)
		killedData, err := partyPoolABI.Methods[poolMethodKilled].Outputs.Pack(killed)
		require.NoError(t, err)

		switch method.Name {
		case ethrpc.MethodTryBlockAndAggregate:
			results := []struct {
				Success    bool
				ReturnData []byte
			}{
				{Success: true, ReturnData: snapData},
			}
			args, unpackErr := method.Inputs.Unpack(callBytes[4:])
			require.NoError(t, unpackErr)
			subCalls := args[1].([]struct {
				Target   common.Address `json:"target"`
				CallData []byte         `json:"callData"`
			})
			if len(subCalls) == 2 {
				results = append(results, struct {
					Success    bool
					ReturnData []byte
				}{Success: true, ReturnData: killedData})
			}
			packed, packErr := method.Outputs.Pack(new(big.Int).SetUint64(blockNum), common.Hash{3}, results)
			require.NoError(t, packErr)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": hexutil.Encode(packed)})
		case ethrpc.MethodAggregate:
			args, unpackErr := method.Inputs.Unpack(callBytes[4:])
			require.NoError(t, unpackErr)
			subCalls := args[0].([]struct {
				Target   common.Address `json:"target"`
				CallData []byte         `json:"callData"`
			})
			returnData := make([][]byte, 0, len(subCalls))
			for _, sc := range subCalls {
				if common.Bytes2Hex(sc.CallData[:4]) == common.Bytes2Hex(partyPoolABI.Methods[poolMethodKilled].ID) {
					returnData = append(returnData, killedData)
				} else {
					returnData = append(returnData, snapData)
				}
			}
			packed, packErr := method.Outputs.Pack(new(big.Int).SetUint64(blockNum), returnData)
			require.NoError(t, packErr)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": hexutil.Encode(packed)})
		default:
			t.Fatalf("unexpected multicall method: %s", method.Name)
		}
	}))
	return srv, &rpcCalls
}

func emptySnapshot(n int) PoolStateSnapshotRPC {
	bases := make([]*big.Int, n)
	fees := make([]*big.Int, n)
	bals := make([]*big.Int, n)
	for i := range n {
		bases[i] = big.NewInt(5000000000)
		fees[i] = big.NewInt(150)
		bals[i] = big.NewInt(0)
	}
	return PoolStateSnapshotRPC{
		Kappa:           big.NewInt(0),
		EffectiveSigmaQ: big.NewInt(0),
		QInternal:       []*big.Int{},
		Bases:           bases,
		FeesPpm:         fees,
		CachedBalances:  bals,
		LpSupply:        big.NewInt(0),
		SigmaSwap:       big.NewInt(0),
		PrevBlockEndSigmaQ: big.NewInt(0),
		GammaAccum:      big.NewInt(0),
		CurrentBlock:    big.NewInt(26532948),
	}
}

func TestPoolTracker_EmptyAndKilledSnapshots(t *testing.T) {
	t.Parallel()

	cfg := &Config{
		DexID:               DexType,
		PartyPlannerAddress: "0x5E9DB9fa66aeA7f254d4A6783b1a6180C4B8AAe3",
		PartyInfoAddress:    "0xefF3Ed388D3887e7C9F375B7f1ad8A0B77C05643",
	}

	stalePool := entity.Pool{
		Address:     "0x75f7c9ea0f9f976ea2652ad2eead9f4a3fcafc8c",
		Exchange:    DexType,
		Type:        DexType,
		Tokens:      fiveTokens(),
		Reserves:    entity.PoolReserves{"100", "200", "300", "400", "500"},
		Extra:       `{"kappa":1,"eSigmaQ":1,"q":[1,1,1,1,1],"bases":[1,1,1,1,1],"fees":[1,1,1,1,1]}`,
		BlockNumber: 25646081,
	}

	t.Run("killed pool with missed event and empty qInternal", func(t *testing.T) {
		srv, calls := newPartyMockRPC(t, emptySnapshot(5), true, 26532948)
		defer srv.Close()

		tracker, err := NewPoolTracker(cfg, ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11")))
		require.NoError(t, err)

		updated, err := tracker.GetNewPoolState(context.Background(), stalePool, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.Equal(t, uint64(26532948), updated.BlockNumber)
		require.Equal(t, entity.PoolReserves{"0", "0", "0", "0", "0"}, updated.Reserves)

		sim, err := NewPoolSimulator(updated)
		require.NoError(t, err)
		_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: updated.Tokens[0].Address, Amount: big.NewInt(1000)},
			TokenOut:      updated.Tokens[1].Address,
		})
		require.ErrorIs(t, err, ErrPoolKilled)

		// Next refresh short-circuits with zero RPC calls.
		callsBefore := calls.Load()
		_, err = tracker.GetNewPoolState(context.Background(), updated, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.Equal(t, callsBefore, calls.Load())
	})

	t.Run("uninitialized drained pool clears stale reserves", func(t *testing.T) {
		srv, _ := newPartyMockRPC(t, emptySnapshot(5), false, 26532949)
		defer srv.Close()

		tracker, err := NewPoolTracker(cfg, ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11")))
		require.NoError(t, err)

		updated, err := tracker.GetNewPoolState(context.Background(), stalePool, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.Equal(t, uint64(26532949), updated.BlockNumber)
		require.Equal(t, entity.PoolReserves{"0", "0", "0", "0", "0"}, updated.Reserves)

		sim, err := NewPoolSimulator(updated)
		require.NoError(t, err)
		_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: updated.Tokens[0].Address, Amount: big.NewInt(1e18)},
			TokenOut:      updated.Tokens[1].Address,
		})
		require.ErrorIs(t, err, ErrUninitialized)
	})

	t.Run("partial corrupt snapshot still fails validation", func(t *testing.T) {
		badSnap := emptySnapshot(5)
		badSnap.Kappa = big.NewInt(10)
		srv, _ := newPartyMockRPC(t, badSnap, false, 26532950)
		defer srv.Close()

		tracker, err := NewPoolTracker(cfg, ethrpc.New(srv.URL).SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11")))
		require.NoError(t, err)

		_, err = tracker.GetNewPoolState(context.Background(), stalePool, pool.GetNewPoolStateParams{})
		require.ErrorIs(t, err, ErrInvalidExtra)
	})
}
