package firstintentprop

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// TestLive lists the pairs, tracks each at the latest block and compares the simulator with the pair's
// getAmountOut for the executor at that block, both ways. Run it with
//
//	FIRSTINTENT_PROP_RPC=<robinhood chain rpc> go test -run TestLive -v ./pkg/liquidity-source/firstintent-prop/
func TestLive(t *testing.T) {
	client := testutil.DialLive(t, testutil.LiveURL(t, "FIRSTINTENT_PROP_RPC"))
	cfg := testConfig()
	cfg.ChainID = valueobject.ChainIDRobinhood
	lister, err := NewPoolsListUpdater(cfg, client.Ethrpc)
	require.NoError(t, err)
	pools, _, err := lister.GetNewPools(t.Context(), nil)
	require.NoError(t, err)
	tracker, err := NewPoolTracker(cfg, client.Ethrpc)
	require.NoError(t, err)

	for _, p := range pools {
		p, err = tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		block := new(uint256.Int).SetUint64(p.BlockNumber).ToBig()
		timestamp, err := client.Ethrpc.NewRequest().SetContext(t.Context()).SetBlockNumber(block).GetCurrentBlockTimestamp()
		require.NoError(t, err)
		p.Timestamp = int64(timestamp)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		expired := p.Timestamp-sim.WrittenAt > sim.TTL
		t.Logf("%s block %d reserves %v live %t callable %t expired %t", p.Address, p.BlockNumber, p.Reserves,
			sim.Live, sim.Callable, expired)
		if expired || !sim.Live || !sim.Callable {
			continue
		}

		for in := range 2 {
			tokenIn, tokenOut := sim.Info.Tokens[in], sim.Info.Tokens[1-in]
			all, err := sim.CalcAmtIn(pool.CalcAmtInParams{
				TokenAmountOut: pool.TokenAmt{Token: tokenOut, Amount: *new(uint256.Int).SetAllOne()}, TokenIn: tokenIn})
			if err != nil {
				t.Logf("nothing to sell of %s: %v", tokenOut, err)
				continue
			}
			for _, share := range []uint64{1, 1_000, 500_000, 999_999, 1_000_000, 1_000_001, 2_000_000} {
				amountIn, _ := new(uint256.Int).MulDivOverflow(&all.TokenAmountIn.Amount, uint256.NewInt(share), uint256.NewInt(1_000_000))
				var want *big.Int
				_, err = client.Ethrpc.NewRequest().SetContext(t.Context()).SetBlockNumber(block).
					SetFrom(common.HexToAddress(testExecutor)).
					AddCall(&ethrpc.Call{ABI: pairABI, Target: p.Address, Method: "getAmountOut",
						Params: []any{in == 0, amountIn.ToBig()}}, []any{&want}).Call()
				require.NoError(t, err)
				got := new(uint256.Int)
				if res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: tokenIn, Amount: *amountIn}, TokenOut: tokenOut}); err == nil {
					got = &res.TokenAmountOut.Amount
				}
				require.Equal(t, want.String(), got.Dec(), "%s of %s", amountIn, tokenIn)
			}
		}
	}
}
