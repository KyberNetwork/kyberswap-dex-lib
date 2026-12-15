package lunarbasev2

import (
	"encoding/json"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// A fork of BSC block 139489011 with local test inventory and oracle updates.
// The optional full vector file uses the same schema as the compact fixture.
type scenario struct {
	Label     string
	Snapshots map[string]Snapshot
	RawPairs  map[string][4]string
	Ctx       struct {
		BlockNumber uint64 `json:"blockNumber,string"`
		Timestamp   uint64 `json:"timestamp,string"`
	}
	Whitelisted bool
	Cases       []struct{ Market, Side, Mode, Amount, Expected, Paid, Received, Fee, Treasury, Remainder string }
}

func vectors(t *testing.T) []scenario {
	t.Helper()
	path := os.Getenv("LUNARBASE_V2_VECTORS")
	if path == "" {
		path = "testdata/fork.json"
	}
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	var data []scenario
	require.NoError(t, json.Unmarshal(b, &data))
	require.NotEmpty(t, data)
	return data
}

const (
	native    = "0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE"
	btcb      = "0x7130d2A12B9BCbFAe4f2634d864A1Ee1Ce3Ead9c"
	nvdab     = "0x02Fca66C1D1aFB4E2A7884261eB00F63598a7436"
	cashToken = "0x55d398326f99059fF775485246999027B3197955"
)

func TestForkVectors(t *testing.T) {
	markets := map[string]string{native: "BNB", btcb: "BTCB", nvdab: "NVDAB"}
	var total, fills int
	for _, s := range vectors(t) {
		sims := make(map[string]*PoolSimulator)
		limits := make(map[string]*big.Int)
		for _, l := range testConfig().Lanes {
			state, ok := s.Snapshots[l.Asset]
			if !ok {
				continue
			}
			ex := Extra{Snapshot: state, BlockHash: hash, Timestamp: s.Ctx.Timestamp, Router: router, Origin: origin, Enabled: true, Whitelisted: s.Whitelisted}
			meta := StaticExtra{Core: coreAddress, Cash: strings.ToLower(cashToken), Base: strings.ToLower(l.Asset), LaneID: l.ID}
			p, err := buildEntity(DexType, meta, ex, s.Ctx.BlockNumber)
			require.NoError(t, err)
			sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, ChainID: valueobject.ChainIDBSC})
			require.NoError(t, err)
			sims[markets[l.Asset]] = sim
			pool.MergeSwapLimits(limits, sim)
		}
		inv := swaplimit.NewInventory(DexType, limits)
		for _, c := range s.Cases {
			total++
			sim := sims[c.Market]
			require.NotNil(t, sim)
			in, out := sim.Info.Tokens[0], sim.Info.Tokens[1]
			if c.Side == "Ask" {
				in, out = out, in
			}
			amount := uint256.MustFromDecimal(c.Amount).ToBig()
			var err error
			var info SwapInfo
			var got *big.Int
			if c.Mode == "ExactIn" {
				var r *pool.CalcAmountOutResult
				r, err = sim.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: in, Amount: amount}, TokenOut: out, Limit: inv})
				if err == nil {
					got, info = r.TokenAmountOut.Amount, r.SwapInfo.(SwapInfo)
				}
			} else {
				var r *pool.CalcAmountInResult
				r, err = sim.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: out, Amount: amount}, TokenIn: in, Limit: inv})
				if err == nil {
					got, info = r.TokenAmountIn.Amount, r.SwapInfo.(SwapInfo)
				}
			}
			snap := sim.Extra.Snapshot
			if c.Expected == "0" || snap.CorePaused || snap.LanePaused || c.Expected[0] < '0' || c.Expected[0] > '9' {
				require.Error(t, err, "%s %+v", s.Label, c)
				continue
			}
			require.NoError(t, err, "%s %+v", s.Label, c)
			require.Equal(t, c.Expected, got.String(), "%s %+v", s.Label, c)
			if c.Paid == "" {
				continue
			}
			fills++
			f := info.fill
			require.Equal(t, c.Paid, f.In.Dec())
			require.Equal(t, c.Received, f.Out.Dec())
			require.Equal(t, c.Fee, f.Partner.Dec())
			require.Equal(t, c.Treasury, f.Treasury.Dec())
			require.Equal(t, c.Remainder, f.Remainder.Dec())
			if strings.HasSuffix(s.Label, "-sequence") {
				sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: in, Amount: f.In.ToBig()}, TokenAmountOut: pool.TokenAmount{Token: out, Amount: f.Out.ToBig()}, SwapInfo: info, SwapLimit: inv})
				require.Equal(t, f.Next, sim.Extra.Snapshot)
			}
		}
	}
	t.Logf("%d cases and %d settlements matched", total, fills)
}

// Independent SDK vectors for a curved path with a negative midpoint.
// The larger bid crosses the target, exercising both curve sections.
func TestCurvedQuotes(t *testing.T) {
	for _, s := range vectors(t) {
		if s.Label != "partner" {
			continue
		}
		state := s.Snapshots[native]
		state.Base.Balance.SetUint64(400_000_000_000_000_000)
		state.FeeMultiplier.SetUint64(3)
		state.Curve = CurveConfig{GEqPpm: 6723391, GImbPpm: 498924002, QMaxBps: 715885, SMaxBps: 1495, DMinBps: 12747, DMaxBps: -9689}
		for _, tc := range []struct {
			buy, exactIn bool
			in, out      string
		}{
			{false, true, "200000000000000000", "106850628681520158246"},
			{false, false, "281520718428040090", "150000000000000000000"},
			{true, true, "150000000000000000000", "205096214553825213"},
			{true, false, "146272794848722675062", "200000000000000000"},
		} {
			amount := tc.in
			if !tc.exactIn {
				amount = tc.out
			}
			f, err := simulate(state, s.Ctx.Timestamp, s.Ctx.BlockNumber, false, tc.buy, tc.exactIn, *uint256.MustFromDecimal(amount))
			require.NoError(t, err)
			require.Equal(t, tc.in, f.In.Dec())
			require.Equal(t, tc.out, f.Out.Dec())
		}
		return
	}
	t.Fatal("missing partner fixture")
}
