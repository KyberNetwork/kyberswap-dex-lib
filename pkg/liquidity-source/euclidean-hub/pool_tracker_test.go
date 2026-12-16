package euclideanhub

import (
	"context"
	"math/big"
	"os"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// TestLiveHyperEVMTrackerAndSimulator runs against live HyperEVM Mainnet (Chain ID 999)
// when EUCLIDEAN_LIVE_TEST=1 is set, proving PoolsListUpdater -> PoolTracker -> PoolSimulator
// hydrate and quote cleanly from EuclideanLens (0x0D8B...3e9) & EuclideanHub (0x932c...0C9).
func TestLiveHyperEVMTrackerAndSimulator(t *testing.T) {
	if os.Getenv("EUCLIDEAN_LIVE_TEST") != "1" {
		t.Skip("set EUCLIDEAN_LIVE_TEST=1 to run live HyperEVM Chain ID 999 RPC test")
	}

	client := ethrpc.New("https://rpc.hyperliquid.xyz/evm")
	client.SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))

	cfg := &Config{
		DexID:       DexType,
		HubAddress:  "0x932cb118F8243eE8143af328A50B5b9F98DB80C9",
		LensAddress: "0x0D8B07Ae790b9BFfBcb166163028d1a22565d3e9",
	}

	updater, err := NewPoolsListUpdater(cfg, client)
	if err != nil {
		t.Fatalf("NewPoolsListUpdater: %v", err)
	}
	pools, meta, err := updater.GetNewPools(context.Background(), nil)
	if err != nil {
		t.Fatalf("GetNewPools: %v", err)
	}
	if len(pools) != 1 || len(meta) == 0 {
		t.Fatalf("expected 1 singleton hub pool, got %d", len(pools))
	}

	tracker, err := NewPoolTracker(cfg, client)
	if err != nil {
		t.Fatalf("NewPoolTracker: %v", err)
	}
	refreshed, err := tracker.GetNewPoolState(context.Background(), pools[0], pool.GetNewPoolStateParams{})
	if err != nil {
		t.Fatalf("GetNewPoolState: %v", err)
	}
	if len(refreshed.Tokens) < 4 {
		t.Fatalf("expected >=4 tokens (USDC, WHYPE, UBTC, UETH), got %d", len(refreshed.Tokens))
	}

	sim, err := NewPoolSimulatorFromEntity(refreshed)
	if err != nil {
		t.Fatalf("NewPoolSimulatorFromEntity: %v", err)
	}
	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testUSDC, Amount: big.NewInt(100_000)},
		TokenOut:      testWHYPE,
	})
	if err != nil {
		t.Fatalf("CalcAmountOut(live): %v", err)
	}
	if res.TokenAmountOut.Amount.Sign() <= 0 {
		t.Fatalf("expected positive WHYPE quote on live mainnet")
	}
	t.Logf("LIVE Chain 999 block=%d quote(0.10 USDC -> WHYPE)=%s wei spreadPpm=%d gas=%d",
		refreshed.BlockNumber, res.TokenAmountOut.Amount, res.SwapInfo.(*SwapInfo).SpreadPpm, res.Gas)
}
