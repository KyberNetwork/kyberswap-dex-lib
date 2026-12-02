package rhammprop

import (
	"context"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/test"
)

const (
	liveRPC       = "https://robinhood-rpc.publicnode.com"
	liveMulticall = "0x2cAC2D899eCC914d704FeaAE33ac1bF36277DaD1" // ArbMulticall2
)

// TestLive_TrackerMatchesVault lists the NVDA pool and tracks it on Robinhood, then checks the
// simulator against the vault's own quote(), at the tracker's block, for an amount between ladder
// samples. A wrong direction map, decimal scale or fee in the ladder fails it. Skipped under
// -short, and when the vault is paused or its price is stale (it reverts every quote then).
func TestLive_TrackerMatchesVault(t *testing.T) {
	test.SkipCI(t)
	if testing.Short() {
		t.Skip("live-network test, skipped under -short")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	client := ethrpc.New(liveRPC).SetMulticallContract(common.HexToAddress(liveMulticall))
	cfg := &Config{DexID: DexType, Vault: liveVault}
	pools, _, err := NewPoolsListUpdater(cfg, client).GetNewPools(ctx, nil)
	require.NoError(t, err)
	var nvda []entity.Pool
	for _, p := range pools {
		if strings.Contains(p.StaticExtra, `"assetId":16`) {
			nvda = append(nvda, p)
		}
	}
	require.Len(t, nvda, 1)
	pools = nvda

	// pool-service fills token decimals after listing; the tracker's sample sizes depend on them.
	pools[0].Tokens[0].Decimals, pools[0].Tokens[1].Decimals = 18, 6
	p, err := NewPoolTracker(client).GetNewPoolState(ctx, pools[0], pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	var extra ladder.Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	if len(extra.Ladders[0]) == 0 || len(extra.Ladders[1]) == 0 {
		t.Skipf("vault paused or price stale: ladders %d/%d", len(extra.Ladders[0]), len(extra.Ladders[1]))
	}

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	// dir 0 sells the asset (kaufen=false), dir 1 buys it with USDG.
	for dir, tokens := range [2][2]string{{p.Tokens[0].Address, p.Tokens[1].Address}, {p.Tokens[1].Address, p.Tokens[0].Address}} {
		in, _ := new(big.Float).Quo(new(big.Float).SetFloat64(extra.Ladders[dir][0].AmountIn()), big.NewFloat(2)).Int(nil)
		got, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tokens[0], Amount: in},
			TokenOut:      tokens[1],
		})
		require.NoError(t, err, "dir %d", dir)

		var want *big.Int
		_, err = client.NewRequest().SetContext(ctx).SetBlockNumber(new(big.Int).SetUint64(p.BlockNumber)).
			AddCall(&ethrpc.Call{ABI: vaultABI, Target: liveVault, Method: "quote",
				Params: []any{uint8(16), dir == 1, in, uint32(0)}}, []any{&want}).Aggregate()
		require.NoError(t, err, "dir %d", dir)
		wantF, _ := want.Float64()
		gotF, _ := got.TokenAmountOut.Amount.Float64()
		assert.InEpsilon(t, wantF, gotF, 0.005, "dir %d", dir)
	}
}
