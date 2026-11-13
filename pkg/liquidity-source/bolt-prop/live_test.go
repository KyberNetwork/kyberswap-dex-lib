package boltprop

import (
	"math/big"
	"os"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const testMulticall = "0xcA11bde05977b3631167028862bE2a173976CA11"

// TestLiveBoltTestnet lists the Bolt testnet pools and compares the simulator with
// simulateSwap at the tracker's block, in both directions (WETH->bUSD, bUSD->WETH).
// Set BOLT_RPC_URL (Base Sepolia) and BOLT_SWAPFEES.
func TestLiveBoltTestnet(t *testing.T) {
	url, swapFees := os.Getenv("BOLT_RPC_URL"), os.Getenv("BOLT_SWAPFEES")
	if url == "" || swapFees == "" {
		t.Skip("set BOLT_RPC_URL and BOLT_SWAPFEES for the live Bolt check")
	}
	client := ethrpc.New(url).SetMulticallContract(common.HexToAddress(testMulticall))
	pools, _, err := NewPoolsListUpdater(&Config{DexID: DexType, SwapFees: swapFees}, client).GetNewPools(t.Context(), nil)
	require.NoError(t, err)
	require.NotEmpty(t, pools)

	for _, p := range pools {
		p.Tokens[0].Decimals, p.Tokens[1].Decimals = 18, 6 // WETH/bUSD routes; others are skipped below
		if p.Tokens[0].Address != "0x4200000000000000000000000000000000000006" {
			p.Tokens[0].Decimals, p.Tokens[1].Decimals = 6, 18
		}
		p, err = NewPoolTracker(nil, client).GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		t.Logf("%s block=%d reserves=%v extra=%s", p.Address, p.BlockNumber, p.Reserves, p.Extra)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
		require.NoError(t, err)
		staticQuote, base := p.Tokens[0].Address, p.Tokens[1].Address
		if p.Extra == `{"l":[null,null]}` {
			t.Logf("  inactive route, no ladder")
			continue
		}
		for _, in := range sim.Extra.Ladders[0] {
			for _, f := range []float64{1, 0.97, 0.5} { // node, then interior points
				amtIn, _ := big.NewFloat(in.AmountIn() * f).Int(nil)
				var want swapResult
				_, err := client.NewRequest().SetContext(t.Context()).SetBlockNumber(new(big.Int).SetUint64(p.BlockNumber)).
					AddCall(&ethrpc.Call{ABI: boltABI, Target: sim.staticExtra.Pool, Method: "simulateSwap",
						Params: []any{common.HexToAddress(staticQuote), amtIn}}, []any{&want}).TryAggregate()
				require.NoError(t, err)
				res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: staticQuote, Amount: amtIn}, TokenOut: base})
				if want.BaseOut == nil || want.BaseOut.Sign() == 0 {
					continue
				}
				require.NoError(t, err)
				diff := new(big.Int).Sub(res.TokenAmountOut.Amount, want.BaseOut)
				rel, _ := new(big.Float).Quo(new(big.Float).SetInt(diff), new(big.Float).SetInt(want.BaseOut)).Float64()
				t.Logf("  in=%s sim=%s chain=%s rel=%.2e", amtIn, res.TokenAmountOut.Amount, want.BaseOut, rel)
				require.Less(t, rel, 1e-3)
				require.Greater(t, rel, -1e-3)
			}
		}
	}
}
