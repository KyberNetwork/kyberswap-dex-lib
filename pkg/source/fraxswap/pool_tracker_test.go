package fraxswap

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	gethabi "github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

const tryBlockAndAggregateABI = `[{"name":"tryBlockAndAggregate","type":"function","inputs":[],
"outputs":[{"name":"blockNumber","type":"uint256"},{"name":"blockHash","type":"bytes32"},
{"name":"returnData","type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]}]`

type result struct {
	Success    bool
	ReturnData []byte
}

func packed(t *testing.T, method gethabi.Method, values ...any) result {
	t.Helper()
	data, err := method.Outputs.Pack(values...)
	require.NoError(t, err)
	return result{Success: true, ReturnData: data}
}

// A pair that holds less than its reserves cannot pay a swap out, so the tracker must not let it be quoted.
func TestPoolTracker_ReservesBackedByBalances(t *testing.T) {
	t.Parallel()
	mc, err := gethabi.JSON(strings.NewReader(tryBlockAndAggregateABI))
	require.NoError(t, err)
	zero := big.NewInt(0)
	reserves := packed(t, pairABI.Methods[poolMethodGetReserveAfterTwamm],
		big.NewInt(1000), big.NewInt(2000), zero, zero, zero)
	fee := packed(t, pairABI.Methods[poolMethodFee], big.NewInt(9970))
	balance := func(v int64) result {
		return packed(t, abi.Erc20ABI.Methods[abi.Erc20BalanceOfMethod], big.NewInt(v))
	}

	for name, tc := range map[string]struct {
		balance0, balance1 result
		want               entity.PoolReserves
	}{
		"exact":             {balance(1000), balance(2000), entity.PoolReserves{"1000", "2000"}},
		"plus TWAMM funds":  {balance(1500), balance(2500), entity.PoolReserves{"1000", "2000"}},
		"token0 short":      {balance(0), balance(2000), entity.PoolReserves{"0", "0"}},
		"token1 short":      {balance(1000), balance(1999), entity.PoolReserves{"0", "0"}},
		"balance0 reverted": {result{}, balance(2000), entity.PoolReserves{"0", "0"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := mc.Methods["tryBlockAndAggregate"].Outputs.Pack(big.NewInt(12), common.Hash{},
				[]result{reserves, fee, tc.balance0, tc.balance1})
			require.NoError(t, err)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID json.RawMessage `json:"id"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": hexutil.Encode(out)})
			}))
			defer srv.Close()
			client := ethrpc.New(srv.URL).SetMulticallContract(
				common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11"))

			got, err := NewPoolTracker(client).GetNewPoolState(context.Background(), entity.Pool{
				Address: "0x0000000000000000000000000000000000000001",
				Tokens: []*entity.PoolToken{{Address: "0x1111111111111111111111111111111111111111"},
					{Address: "0x2222222222222222222222222222222222222222"}},
			}, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Reserves)
		})
	}
}
