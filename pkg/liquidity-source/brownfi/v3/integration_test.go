package brownfiv3

import (
	"context"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	poolAddr    = "0x3e6200dc34c3b5967e7bbdcf5fa74153348e9694"
	wethAddr    = "0x2f6f07cdcf3588944bf4c42ac74ff24bf56e7590"
	usdcAddr    = "0x549943e04f40284185054145c6e4e9568c1d3241"
	factoryAddr = "0x6Ccf36d3EaE84b2eB608704070B90f4419BBcD28"
	mc3Addr     = "0xcA11bde05977b3631167028862bE2a173976CA11"
)

// TestIntegration_CalcAmountOut fetches live state for the WETH/USDC pool and
// compares our off-chain computeSwapPrices against the on-chain getSwapPrices
// to pinpoint the source of price discrepancy.
func TestIntegration_CalcAmountOut(t *testing.T) {
	if os.Getenv("CI") != "" {
		t.Skip("skipping integration test in CI")
	}

	rpcURL := os.Getenv("BERACHAIN_RPC")
	if rpcURL == "" {
		rpcURL = "https://berachain.drpc.org"
	}

	rpcClient := ethrpc.New(rpcURL)
	rpcClient.SetMulticallContract(common.HexToAddress(mc3Addr))

	cfg := &Config{
		DexID:          DexType,
		ChainID:        valueobject.ChainIDBerachain,
		FactoryAddress: factoryAddr,
		Multicall3:     mc3Addr,
	}
	cfg.Pyth.Urls = []string{pythDefaultUrl}

	seed := entity.Pool{
		Address:  poolAddr,
		Exchange: DexType,
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: wethAddr, Decimals: 18, Swappable: true},
			{Address: usdcAddr, Decimals: 6, Swappable: true},
		},
		Reserves: []string{"0", "0"},
		Extra:    "{}",
	}

	tracker, err := NewPoolTracker(cfg, rpcClient)
	require.NoError(t, err)

	ctx := context.Background()
	updated, err := tracker.GetNewPoolState(ctx, seed, pool.GetNewPoolStateParams{})
	require.NoError(t, err)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(updated.Extra), &extra))

	t.Logf("=== Pool state ===")
	t.Logf("reserves:        %v", updated.Reserves)
	t.Logf("Price0 (Q64):    %s", extra.Price0)
	t.Logf("Price1 (Q64):    %s", extra.Price1)
	t.Logf("AmmPrice (Q64):  %s", extra.AmmPrice)
	t.Logf("Fee: %d  Gamma: %d  Lambda: %d  PythWeight: %d", extra.Fee, extra.Gamma, extra.Lambda, extra.PythWeight)

	// ── On-chain getSwapPrices for USDC→WETH (amount0Out=1, amount1Out=0) ───
	r0, _ := new(big.Int).SetString(updated.Reserves[0], 10)
	r1, _ := new(big.Int).SetString(updated.Reserves[1], 10)
	type swapPricesResult struct {
		SPrice0    *big.Int
		SPrice1    *big.Int
		PythPrice0 *big.Int
		PythPrice1 *big.Int
		AmmPrice   *big.Int
		AdjPrice   *big.Int
	}
	var onChain swapPricesResult
	_, err = rpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{
			ABI:    brownFiV3FactoryABI,
			Target: factoryAddr,
			Method: factoryMethodGetSwapPrices,
			Params: []any{
				common.HexToAddress(poolAddr),
				r0, r1,
				uint8(18), uint8(6),
				big.NewInt(1), big.NewInt(0), // amount0Out=1 → tokenOut=WETH
			},
		}, []any{&onChain}).
		Call()
	require.NoError(t, err)

	t.Logf("=== On-chain getSwapPrices (amount0Out=1, USDC→WETH) ===")
	t.Logf("sPrice0  (WETH, Q64): %s", onChain.SPrice0)
	t.Logf("sPrice1  (USDC, Q64): %s", onChain.SPrice1)
	t.Logf("pythPrice0 (Q64):     %s", onChain.PythPrice0)
	t.Logf("pythPrice1 (Q64):     %s", onChain.PythPrice1)
	t.Logf("ammPrice   (Q64):     %s", onChain.AmmPrice)
	t.Logf("adjPrice   (Q64):     %s", onChain.AdjPrice)

	// ── Our off-chain computeSwapPrices ───────────────────────────────────
	sim, err := NewPoolSimulator(pool.FactoryParams{
		EntityPool: updated,
		ChainID:    valueobject.ChainIDBerachain,
	})
	require.NoError(t, err)

	offPriceIn, offPriceOut, offAdj, _, isSell, err := sim.swapContext(0)
	require.NoError(t, err)

	t.Logf("=== Off-chain swapContext (USDC→WETH, indexOut=0) ===")
	t.Logf("isSell:           %v", isSell)
	t.Logf("priceIn  (Q64):   %s", offPriceIn)
	t.Logf("priceOut (Q64):   %s", offPriceOut)
	t.Logf("adjPrice (Q64):   %s", offAdj)

	// ── Compare prices ────────────────────────────────────────────────────
	onChainPriceOut := uint256.MustFromBig(onChain.SPrice0) // sPrice0 = WETH price (base, isSell=true)
	onChainPriceIn := uint256.MustFromBig(onChain.SPrice1)  // sPrice1 = USDC price
	onChainAdj := uint256.MustFromBig(onChain.AdjPrice)

	diffOut := new(big.Int).Sub(offPriceOut.ToBig(), onChainPriceOut.ToBig())
	diffIn := new(big.Int).Sub(offPriceIn.ToBig(), onChainPriceIn.ToBig())
	diffAdj := new(big.Int).Sub(offAdj.ToBig(), onChainAdj.ToBig())
	t.Logf("=== Price deltas (off-chain minus on-chain) ===")
	t.Logf("priceOut delta: %s", diffOut)
	t.Logf("priceIn  delta: %s", diffIn)
	t.Logf("adjPrice delta: %s", diffAdj)

	// Log price divergence — expected to be small (~Pyth staleness, not a formula bug).
	// AMM formula is scale-invariant: same priceOut/priceIn ratio → same amountOut.
	// Divergence here = USDC Pyth price differs between our fetch and on-chain cache.
	t.Logf("priceOut relative delta: %.6f%%", float64(diffOut.Int64())/float64(onChainPriceOut.ToBig().Int64())*100)
}

// TestIntegration_AdapterPrices compares quoted prices with getSwapPrices for pools whose feeds BrownFi serves from
// RedStone or Hypercore. One eth_call pushes the update data then reads the price, as a swap does.
func TestIntegration_AdapterPrices(t *testing.T) {
	if os.Getenv("CI") != "" {
		t.Skip("skipping integration test in CI")
	}
	pythABI, err := abi.JSON(strings.NewReader(`[{"name":"updatePriceFeeds","type":"function","stateMutability":"payable",
		"inputs":[{"name":"d","type":"bytes[]"}],"outputs":[{"type":"uint256"}]}]`))
	require.NoError(t, err)

	for _, tc := range []struct {
		name, rpc, factory, wrapper, pool, token0, token1 string
		dec0, dec1                                        uint8
		chainID                                           valueobject.ChainID
	}{
		{"berachain WBERA/HONEY", "https://rpc.berachain.com", factoryAddr, "0xCCa5E9b5CC10fF21C880B6eBE96F537ae371F58C",
			"0x3e0fd2ce4d5b7e5f6c34e26c48a2dbd9f8d7d88c", "0x6969696969696969696969696969696969696969",
			"0xfcbd14dc51f0a4d49d5e53c2e0950e0bc26d0dce", 18, 18, valueobject.ChainIDBerachain},
		{"hyperevm WHYPE/USDT0", "https://rpc.hyperliquid.xyz/evm", "0x6A4Bd89709b67eC846F02cF9E95A0dd2Fb515720",
			"0x939105caDd47A995f683C40a0e3abB612Ce5fE81", "0x91ab7159210b8a79dadb486a0ad1e03ff786e151",
			"0x5555555555555555555555555555555555555555", "0xb8ce59fc3717ada4c02eadf9682a9e934f625ebb", 18, 6,
			valueobject.ChainIDHyperEVM},
		{"robinhood WETH/USDG", "https://rpc.mainnet.chain.robinhood.com", "0x831880Bd3b331249DF63bacC6e21495e5e8f1eAA",
			"0x8678b0C38EdaF88e8613B49Fee67B3d81175e7F6", "0x9fae770e44e64f22b4fd5c2974a78f067640c90b",
			"0x0bd7d308f8e1639fab988df18a8011f41eacad73", "0x5fc5360d0400a0fd4f2af552add042d716f1d168", 18, 6,
			valueobject.ChainIDRobinhood},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rpcClient := ethrpc.New(tc.rpc)
			rpcClient.SetMulticallContract(common.HexToAddress(mc3Addr))
			cfg := &Config{DexID: DexType, ChainID: tc.chainID, FactoryAddress: tc.factory, Multicall3: mc3Addr}
			cfg.Pyth.Urls = []string{"https://api.brownfi.io/pyth/v2/updates/price/latest"}
			tracker, err := NewPoolTracker(cfg, rpcClient)
			require.NoError(t, err)
			updated, err := tracker.GetNewPoolState(context.Background(), entity.Pool{
				Address: tc.pool, Exchange: DexType, Type: DexType,
				Tokens: []*entity.PoolToken{{Address: tc.token0, Decimals: tc.dec0, Swappable: true},
					{Address: tc.token1, Decimals: tc.dec1, Swappable: true}},
				Reserves: []string{"0", "0"}, Extra: "{}",
			}, pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: updated, ChainID: tc.chainID})
			require.NoError(t, err)

			for indexOut := range 2 {
				var unused *big.Int // ethrpc needs an output; the call returns nothing, so it is reported as failed
				var onChain struct{ SPrice0, SPrice1, PythPrice0, PythPrice1, AmmPrice, AdjPrice *big.Int }
				out := [2]*big.Int{big.NewInt(int64(1 - indexOut)), big.NewInt(int64(indexOut))}
				_, err := rpcClient.NewRequest().SetContext(context.Background()).
					AddCall(&ethrpc.Call{ABI: pythABI, Target: tc.wrapper, Method: "updatePriceFeeds",
						Params: []any{sim.PriceUpdateData}}, []any{&unused}).
					AddCall(&ethrpc.Call{ABI: brownFiV3FactoryABI, Target: tc.factory, Method: factoryMethodGetSwapPrices,
						Params: []any{common.HexToAddress(tc.pool), sim.reserves[0].ToBig(), sim.reserves[1].ToBig(),
							tc.dec0, tc.dec1, out[0], out[1]}}, []any{&onChain}).
					TryBlockAndAggregate()
				require.NoError(t, err)
				priceIn, priceOut, _, _, _, simErr := sim.swapContext(indexOut)
				if onChain.SPrice0 == nil { // on-chain spread is over disThreshold, so the quote must fail too
					require.Error(t, simErr)
					continue
				}
				require.NoError(t, simErr)
				f := func(x *big.Int) float64 { v, _ := x.Float64(); return v }
				chain := [2]float64{f(onChain.SPrice0), f(onChain.SPrice1)}
				bps := (priceOut.Float64()/priceIn.Float64()/(chain[indexOut]/chain[1-indexOut]) - 1) * 1e4
				t.Logf("indexOut %d: price delta %.4f bps", indexOut, bps)
				require.InDelta(t, 0, bps, 2) // prices move between the two reads
			}
		})
	}
}
