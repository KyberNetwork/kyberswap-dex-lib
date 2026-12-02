//go:build integration

package spireprop

import (
	"context"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	liveEntrypoint = "0x98c1d9e102eb2806d902b13186bdc7892ac4ffba"
	liveFactory    = "0x2363121350056E9E278E457a543CA3BE65FfDa0C"
	liveExecutor   = "0x8F10B468b06c6FD214B65F87778827F7D113f996"
)

type quoteAtResult struct{ AmountOut, Fee *big.Int }

var fixtureAmounts = func() (amounts []string) {
	for k := 0; k <= 21; k++ {
		amounts = append(amounts, "1"+strings.Repeat("0", k), "37"+strings.Repeat("0", k))
	}
	return
}()

// TestLiveParity lists, tracks and quotes every live pair, then compares each quote
// with vault.quoteAt at the snapshot block plus the execution lag. SPIRE_FIXTURE_PATH
// optionally writes the snapshot used by TestChainParity.
func TestLiveParity(t *testing.T) {
	endpoint := os.Getenv("SPIRE_RPC_URL")
	if endpoint == "" {
		t.Fatal("SPIRE_RPC_URL is required for the explicit integration build")
	}
	_ = logger.SetLogLevel("error")
	fail := func(stage string, err error) {
		t.Helper()
		t.Fatalf("%s: %s", stage, strings.ReplaceAll(err.Error(), endpoint, "<rpc>"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client := ethrpc.New(endpoint).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11"))
	cfg := &Config{DexID: DexType, Entrypoint: liveEntrypoint, Factory: liveFactory, Executor: liveExecutor, ExecutionLagBlocks: 2}
	lister, err := NewPoolsListUpdater(cfg, client)
	require.NoError(t, err)
	listed, metadata, err := lister.GetNewPools(ctx, nil)
	if err != nil {
		fail("list", err)
	}
	require.NotEmpty(t, listed)
	again, _, err := lister.GetNewPools(ctx, metadata)
	require.NoError(t, err)
	require.Empty(t, again, "discovery must not repeat known pools")
	tracker, err := NewPoolTracker(cfg, client)
	require.NoError(t, err)

	var fixture []PoolFixture
	executable := 0
	for _, entityPool := range listed {
		p, err := tracker.GetNewPoolState(ctx, entityPool, pool.GetNewPoolStateParams{})
		if err != nil {
			fail("track", err)
		}
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		if err != nil {
			fail("construct", err)
		}
		pf := PoolFixture{Pool: p, Taker: liveExecutor}
		req := client.NewRequest().SetContext(ctx).SetBlockNumber(new(big.Int).SetUint64(p.BlockNumber))
		vault, base := sim.StaticExtra.Vault, common.HexToAddress(p.Tokens[0].Address)
		var cases []QuoteCase
		outs := make([]quoteAtResult, 12*len(fixtureAmounts))
		// Lags straddle the age-fee cliff and the expiry so the projection is exercised.
		word := UnpackWord(&sim.Extra.Word)
		age0 := uint64(uint32(p.BlockNumber) - word.BlockStamp)
		cliff := uint64(max(word.CliffBlocks, sim.Extra.MinCliffBlocks))
		lags := []uint64{0, 2}
		for _, lag := range []uint64{cliff - age0, cliff - age0 + 3, uint64(sim.Extra.MaxAgeBlocks) - age0, uint64(sim.Extra.MaxAgeBlocks) - age0 + 1} {
			if lag < 4000 { // skips unsigned wrap when the quote is already past the cliff
				lags = append(lags, lag)
			}
		}
		for _, lag := range lags {
			for side := 0; side < 2; side++ {
				for _, a := range fixtureAmounts {
					amount, _ := new(big.Int).SetString(a, 10)
					cases = append(cases, QuoteCase{IndexIn: side, AmountIn: a, Block: p.BlockNumber + lag})
					req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "quoteAt", Params: []any{base,
						common.HexToAddress(p.Tokens[side].Address), amount, common.HexToAddress(liveExecutor),
						new(big.Int).SetUint64(p.BlockNumber + lag), new(big.Int)}}, []any{&outs[len(cases)-1]})
				}
			}
		}
		resp, err := req.TryAggregate()
		if err != nil {
			fail("quoteAt", err)
		}
		for i := range cases {
			if resp.Result[i] && outs[i].AmountOut != nil {
				cases[i].AmountOut = outs[i].AmountOut.String()
			}
			amount, _ := new(big.Int).SetString(cases[i].AmountIn, 10)
			res, err := sim.QuoteAt(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: p.Tokens[cases[i].IndexIn].Address, Amount: amount},
				TokenOut: p.Tokens[1-cases[i].IndexIn].Address}, cases[i].Block)
			if cases[i].AmountOut == "" || cases[i].AmountOut == "0" {
				require.Error(t, err, "simulator accepted a quote the vault rejects: %s %+v", p.Address, cases[i])
				continue
			}
			require.NoError(t, err, "%s %+v", p.Address, cases[i])
			require.Equal(t, cases[i].AmountOut, res.TokenAmountOut.Amount.String(), "%s %+v", p.Address, cases[i])
			executable++
		}
		// Keep the fixture small: every executable quote plus a few rejected ones.
		rejected := 0
		for _, c := range cases {
			if c.AmountOut != "" && c.AmountOut != "0" || rejected < 8 {
				pf.Quotes = append(pf.Quotes, c)
				if c.AmountOut == "" || c.AmountOut == "0" {
					rejected++
				}
			}
		}
		fixture = append(fixture, pf)
	}
	require.GreaterOrEqual(t, executable, 60)
	if path := os.Getenv("SPIRE_FIXTURE_PATH"); path != "" {
		raw, err := json.Marshal(fixture)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, append(raw, '\n'), 0o644))
	}
	for _, pf := range fixture {
		t.Logf("pool %s tokens=%s", pf.Pool.Address, pf.Pool.Tokens[0].Address)
	}
	t.Logf("pools=%d executable quotes matched to the wei=%d", len(listed), executable)
}
