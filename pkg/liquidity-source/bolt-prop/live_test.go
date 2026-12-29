package boltprop

import (
	"math"
	"math/big"
	"os"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	arbSwapFees = "0x4605A10E574e70F90116C03BE468F4ceB1838576"
	// ArbMulticall2: Multicall3 reports the L1 block on Arbitrum, which cannot pin a read.
	arbMulticall = "0x7eCfBaa8742fDf5756DAC92fbc8b90a19b8815bF"
)

var arbDecimals = map[string]uint8{
	"0xaf88d065e77c8cc2239327c5edb3a432268e5831": 6,  // USDC
	"0x004b506865409877c9fa29bfb1eba929984b9bbc": 6,  // USDG
	"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9": 6,  // USDT
	"0x2f2a2543b76a4166549f7aab2e75bef0aefc5b0f": 8,  // WBTC
	"0x82af49447d8a07e3bd95bd0d56f35241523fbab1": 18, // WETH
}

// TestLiveBoltArbitrum lists the Arbitrum pools and compares the simulator with simulateSwap at
// the tracker's block, at every ladder node and between nodes, in both directions.
// Set BOLT_RPC_URL to an Arbitrum One RPC.
func TestLiveBoltArbitrum(t *testing.T) {
	url := os.Getenv("BOLT_RPC_URL")
	if url == "" {
		t.Skip("set BOLT_RPC_URL for the live Bolt check")
	}
	client := ethrpc.New(url).SetMulticallContract(common.HexToAddress(arbMulticall))
	pools, _, err := NewPoolsListUpdater(&Config{DexID: DexType, SwapFees: arbSwapFees}, client).
		GetNewPools(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, pools, 6, "12 (pool, quote) routes forming 6 opposite pairs")

	tracker := NewPoolTracker(&Config{DexID: DexType, SwapFees: arbSwapFees}, client)
	for _, p := range pools {
		for _, tk := range p.Tokens {
			tk.Decimals = arbDecimals[tk.Address]
		}
		p, err = tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		t.Logf("%s block=%d reserves=%v extra=%s", p.Address, p.BlockNumber, p.Reserves, p.Extra)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
		require.NoError(t, err)

		for dir := range 2 {
			quote, base := p.Tokens[dir].Address, p.Tokens[1-dir].Address
			nodes := sim.Extra.Ladders[dir]
			require.NotEmpty(t, nodes)

			var maxRel float64
			prev := 0.
			for _, node := range nodes {
				for _, in := range []float64{(prev + node.AmountIn()) / 2, node.AmountIn()} {
					amtIn, _ := big.NewFloat(in).Int(nil)
					var want swapResult
					_, err := client.NewRequest().SetContext(t.Context()).SetBlockNumber(new(big.Int).SetUint64(p.BlockNumber)).
						AddCall(&ethrpc.Call{ABI: boltABI, Target: sim.staticExtra.Pools[dir], Method: "simulateSwap",
							Params: []any{common.HexToAddress(quote), amtIn, anyRecipient}}, []any{&want}).Aggregate()
					require.NoError(t, err)
					res, err := testutil.QuoteOut(sim, testutil.CalcAmountOutParams{
						TokenAmountIn: pool.TokenAmount{Token: quote, Amount: amtIn}, TokenOut: base})
					require.NoError(t, err)
					wantF := want.BaseOut.Float64()
					gotF, _ := res.TokenAmountOut.Amount.Float64()
					rel := gotF/wantF - 1
					maxRel = math.Max(maxRel, math.Abs(rel))
					// 1 unit of slack: WBTC (8 decimals) outputs can be a few thousand units.
					if math.Abs(gotF-wantF) > 1 {
						require.InDelta(t, 0, rel, 1e-4)
					}
				}
				prev = node.AmountIn()
			}
			t.Logf("  dir %d max |rel| = %.2e", dir, maxRel)
		}
	}

	// A one-direction entity picks up its missing pool on the next refresh.
	p := pools[0]
	full := p.StaticExtra
	var static StaticExtra
	require.NoError(t, json.Unmarshal([]byte(full), &static))
	static.Pools[1] = ""
	half, err := json.Marshal(static)
	require.NoError(t, err)
	p.StaticExtra = string(half)
	p, err = tracker.GetNewPoolState(t.Context(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.JSONEq(t, full, p.StaticExtra)
}
