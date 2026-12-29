package velodromev1

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// The getters, storage word and share of the fee that left the reserves of real pairs, the share measured from their
// Sync and Swap logs.
func TestPoolTracker_FeeKept(t *testing.T) {
	t.Parallel()
	vault := common.HexToAddress("0x1")
	for _, tc := range []struct {
		name, exchange      string
		fees, poolFees      common.Address
		split               *uint256.Int
		slot, word          string
		left                uint8
		wantNoStorageAccess bool
	}{
		{name: "thena", exchange: "thena", fees: vault, left: 100, wantNoStorageAccess: true},
		{name: "aeon-v2 with poolFees", exchange: "aeon-v2", poolFees: vault, left: 100, wantNoStorageAccess: true},
		{name: "aeon-v2 without a vault", exchange: "aeon-v2", left: 0, wantNoStorageAccess: true},
		{name: "ramses with fee()", exchange: "ramses", split: uint256.NewInt(50000), left: 0, wantNoStorageAccess: true},
		{name: "swyrl-v2", exchange: "swyrl-v2", split: uint256.NewInt(0), left: 0, wantNoStorageAccess: true},
		{name: "ra-exchange 80", exchange: "ra-exchange", fees: vault, split: uint256.NewInt(80), left: 25,
			wantNoStorageAccess: true},
		{name: "pharaoh 160", exchange: "pharaoh", fees: vault, split: uint256.NewInt(160), left: 50,
			wantNoStorageAccess: true},
		{name: "ramses 19, no gauge", exchange: "ramses", fees: vault, split: uint256.NewInt(19), slot: "0x16",
			word: "0x00000000000000000000aaa2564deb34763e3d05162ed3f5c2658691f4990013", left: 5},
		{name: "ramses 170, gauge", exchange: "ramses", fees: vault, split: uint256.NewInt(170), slot: "0x16",
			word: "0x00000000000000000000aaa2564deb34763e3d05162ed3f5c2658691f49901aa", left: 100},
		{name: "nile 42, stable, no gauge", exchange: "nile", fees: vault, split: uint256.NewInt(42), slot: "0x3",
			word: "0x000000000000000000000000000000000000000000000000000000000000012a", left: 10},
		{name: "nile 42, another layout: the vault's part counts", exchange: "nile", fees: vault,
			split: uint256.NewInt(42), slot: "0x3",
			word: "0x0000000000000000000000000000000000000000000000000000000000000000", left: 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reads := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads++
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
					Params []string        `json:"params"`
				}
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				assert.Equal(t, "eth_getStorageAt", req.Method)
				assert.Equal(t, common.HexToHash(tc.slot), common.HexToHash(req.Params[1]))
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"%s"}`, req.ID, tc.word)
			}))
			defer srv.Close()
			d := &PoolTracker{config: &Config{DexID: tc.exchange}, ethrpcClient: ethrpc.New(srv.URL)}
			assert.Equal(t, 100-tc.left, d.feeKept(context.Background(), "0x2", tc.fees, tc.poolFees, tc.split))
			assert.Equal(t, tc.wantNoStorageAccess, reads == 0)
		})
	}
}

// Real swaps: the input reserve after UpdateState is the one the pair synced, or the next hop is misquoted.
func TestPoolSimulator_UpdateState_FeeKept(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                       string
		fee, feePrecision          uint64
		kept                       uint8
		in                         int
		before                     [2]string
		after, amountIn, amountOut string
	}{
		{ // fraxtal ra-exchange 0xaa08c24a76a1ad5de28bc56b23413d13b8be6eeb, block 45855781
			"a quarter of the fee leaves", 25, 10000, 75, 0,
			[2]string{"865953109552342177179", "549635213204536739"},
			"866230617550179776035",
			"277681548805602357", "175752376802471",
		},
		{ // robinhood ramses 0xbc2f6fed647e917fd60c8990f2c6b91f0c426f12, block 148838034
			"all of the fee stays", 7000, 1000000, 100, 1,
			[2]string{"52841819672480599482863", "2504322419"},
			"2509072392",
			"4749973", "99336926238901596886",
		},
	} {
		for _, withBalances := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, balances %t", tc.name, withBalances), func(t *testing.T) {
				t.Parallel()
				extra := PoolExtra{Fee: tc.fee, FeeKept: tc.kept}
				if withBalances {
					extra.Balance0, extra.Balance1 = big256.New(tc.before[0]), big256.New(tc.before[1])
				}
				extraBytes, err := json.Marshal(extra)
				require.NoError(t, err)
				tokens := []string{"a", "b"}
				p := entity.Pool{
					Tokens:      []*entity.PoolToken{{Address: "a", Decimals: 18}, {Address: "b", Decimals: 18}},
					Reserves:    tc.before[:],
					Extra:       string(extraBytes),
					StaticExtra: fmt.Sprintf(`{"feePrecision":%d}`, tc.feePrecision),
				}
				in := pool.TokenAmt{Token: tokens[tc.in], Amount: *big256.New(tc.amountIn)}
				out := pool.TokenAmt{Token: tokens[1-tc.in], Amount: *big256.New(tc.amountOut)}

				sim, err := NewPoolSimulator(p)
				require.NoError(t, err)
				res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: out.Token})
				require.NoError(t, err)
				assert.False(t, res.TokenAmountOut.Amount.Lt(&out.Amount)) // the pair accepted amountOut
				sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: out, SwapInfo: res.SwapInfo})
				assert.Equal(t, tc.after, sim.reserves[tc.in].Dec())

				// exact out books the same share
				sim, err = NewPoolSimulator(p)
				require.NoError(t, err)
				resIn, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: out, TokenIn: in.Token})
				require.NoError(t, err)
				quoted := resIn.TokenAmountIn.Amount
				sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: *resIn.TokenAmountIn, TokenAmountOut: out,
					SwapInfo: resIn.SwapInfo})
				fee := quoted.Uint64() * tc.fee / tc.feePrecision
				want := new(uint256.Int).Add(big256.New(tc.before[tc.in]), &quoted)
				want.SubUint64(want, fee*(100-uint64(tc.kept))/100)
				assert.Equal(t, want.Dec(), sim.reserves[tc.in].Dec())
			})
		}
	}
}
