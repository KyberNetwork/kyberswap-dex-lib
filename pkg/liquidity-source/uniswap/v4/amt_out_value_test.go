package uniswapv4

import (
	"math/rand"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// randomValueTestPool is newProtocolFeeTestPool's pool with random protocol fees per direction (none, equal or
// unequal: a direction whose swap fee is not the pool's stored fee) and LP fee, without a hook or with one that
// overrides the LP fee.
func randomValueTestPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	fees := []uint32{0, 500, 1000}
	lp := []uint32{100, 500, 3000}[rng.Intn(3)]
	slot0 := Slot0Data{ProtocolFee: packProtocolFee(fees[rng.Intn(3)], fees[rng.Intn(3)]), LpFee: lp}
	if rng.Intn(3) == 0 {
		hookExtra, err := json.Marshal(map[string]FeeAmount{"fee": FeeAmount(lp * 2)})
		require.NoError(t, err)
		return newProtocolFeeTestPool(t, slot0, 0x800000, overrideHookAddr, hookExtra)
	}
	return newProtocolFeeTestPool(t, slot0, lp, common.Address{}, nil)
}

// The quoter's value quotes are CalcAmtOut's values, errors included, on a sampler's grids, both directions on one
// quoter, with full quotes between: plain swaps (the v3 quoter's value) and the rest (CalcAmtOut's value) alike.
func TestAmtOutQuoterValueMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(29))
	var quotes, valid int
	for range testutil.Rounds(60) {
		sim := randomValueTestPool(t, rng)
		for _, dir := range [][2]string{{pfToken0, pfToken1}, {pfToken1, pfToken0}} {
			for _, grid := range testutil.AmtOutGrids(rng, 1+rng.Intn(140)) {
				q := pool.NewAmtOutQuoter(sim, dir[0], dir[1]).(*AmtOutQuoter)
				for _, x := range grid {
					in, out := dir[0], dir[1]
					if rng.Intn(10) == 0 {
						in, out = out, in
					}
					params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: x}, TokenOut: out}
					want, werr := sim.CalcAmtOut(params)
					if rng.Intn(5) == 0 {
						got, gerr := q.CalcAmtOut(params)
						require.Equal(t, werr, gerr)
						require.Equal(t, want, got)
					}
					v, verr := q.CalcAmtOutValue(params)
					if d := testutil.AmtOutValueDiff(want, werr, v, verr); d != "" {
						t.Fatalf("%s %s->%s: %s", x.Dec(), in, out, d)
					}
					quotes++
					if v.IsValid() {
						valid++
					}
				}
			}
		}
	}
	t.Logf("%d value quotes, %d valid", quotes, valid)
	require.Greater(t, valid, quotes/4)
}

// A plain value quote builds no result: fewer allocations than CalcAmtOut on the same quoter.
func TestAmtOutQuoterValueAllocatesLess(t *testing.T) {
	sim := newProtocolFeeTestPool(t, Slot0Data{ProtocolFee: packProtocolFee(1000, 1000), LpFee: 3000}, 3000,
		common.Address{}, nil)
	for _, dir := range [][2]string{{pfToken0, pfToken1}, {pfToken1, pfToken0}} {
		q := pool.NewAmtOutQuoter(sim, dir[0], dir[1]).(*AmtOutQuoter)
		params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: dir[0],
			Amount: *new(uint256.Int).Lsh(uint256.NewInt(1), 60)}, TokenOut: dir[1]}
		v, err := q.CalcAmtOutValue(params)
		require.NoError(t, err)
		require.True(t, v.IsValid())
		value := testutil.Allocs(50, func() { _, _ = q.CalcAmtOutValue(params) })
		full := testutil.Allocs(50, func() { _, _ = q.CalcAmtOut(params) })
		require.Zero(t, value)
		require.GreaterOrEqual(t, full, 3.0)
	}
}

// A token-taxed pool's value quotes are CalcAmtOut's (its taxes applied), on the sampler's grids both ways.
func TestAmtOutQuoterValueTaxedPool(t *testing.T) {
	t.Parallel()
	sim := taxPool(t, mPendleTaxed)
	rng := rand.New(rand.NewSource(53))
	for _, dir := range [][2]string{{taxPoolMPendle, taxPoolUSDC}, {taxPoolUSDC, taxPoolMPendle}} {
		for _, grid := range testutil.AmtOutGrids(rng, 70) {
			q := pool.NewAmtOutQuoter(sim, dir[0], dir[1]).(*AmtOutQuoter)
			for _, x := range grid {
				params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: dir[0], Amount: x}, TokenOut: dir[1]}
				want, werr := sim.CalcAmtOut(params)
				v, verr := q.CalcAmtOutValue(params)
				if d := testutil.AmtOutValueDiff(want, werr, v, verr); d != "" {
					t.Fatalf("%s %s->%s: %s", x.Dec(), dir[0], dir[1], d)
				}
			}
		}
	}
}

// valueMatchesOnGrids checks the quoter's value quotes against CalcAmtOut's on the sampler's grids, for every pair of
// the given tokens.
func valueMatchesOnGrids(t *testing.T, sim *PoolSimulator, rng *rand.Rand, maxBits int, tokens ...string) {
	t.Helper()
	for _, in := range tokens {
		for _, out := range tokens {
			if in == out {
				continue
			}
			for _, grid := range testutil.AmtOutGrids(rng, maxBits) {
				q := pool.NewAmtOutQuoter(sim, in, out).(*AmtOutQuoter)
				for _, x := range grid {
					params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: x}, TokenOut: out}
					want, werr := sim.CalcAmtOut(params)
					v, verr := q.CalcAmtOutValue(params)
					if d := testutil.AmtOutValueDiff(want, werr, v, verr); d != "" {
						t.Fatalf("%s %s->%s: %s", x.Dec(), in, out, d)
					}
				}
			}
		}
	}
}

// On Arc a native-flagged token's amounts are rescaled: the value quotes are CalcAmtOut's.
func TestAmtOutQuoterValueArc(t *testing.T) {
	t.Parallel()
	var ent entity.Pool
	require.NoError(t, json.Unmarshal([]byte(arcNativePoolJSON), &ent))
	sim, err := NewPoolSimulator(ent, valueobject.ChainIDArc)
	require.NoError(t, err)
	valueMatchesOnGrids(t, sim, rand.New(rand.NewSource(59)), 100, sim.Info.Tokens[0], sim.Info.Tokens[1])
}

// A pool that is its Few token's own wrap pool pays its output out of the Few input's underlying balance: the
// value quotes are CalcAmtOut's, its unwrap error included; so are the routes through the underlying tokens.
func TestAmtOutQuoterValueFewWrapper(t *testing.T) {
	t.Parallel()
	sim := newFewTestPool(t, `[132281398554,500000000000]`)
	sim.fewWrapperIdx = 0 // the pool as fwUSDC's own wrap pool
	in := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: fewTestFwUSDC,
		Amount: *uint256.NewInt(2 * fewTestFwUSDCReserve)}, TokenOut: fewTestFwUSDT}
	_, err := sim.CalcAmtOut(in)
	require.ErrorIs(t, err, ErrFewUnwrapExceeded)
	valueMatchesOnGrids(t, sim, rand.New(rand.NewSource(61)), 45, fewTestFwUSDC, fewTestFwUSDT, fewTestUSDC,
		fewTestUSDT)
}

// An input whose output passes int128 is CalcAmtOut's error on the plain path too.
func TestAmtOutQuoterValueInt128(t *testing.T) {
	t.Parallel()
	sim := newHugeSupplyPool(t)
	q := pool.NewAmtOutQuoter(sim, hugeSupplyToken, valuableToken).(*AmtOutQuoter)
	params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: hugeSupplyToken,
		Amount: *uint256.MustFromBig(bignumber.TenPowInt(25))}, TokenOut: valuableToken}
	_, err := q.CalcAmtOutValue(params)
	require.ErrorIs(t, err, ErrAmountExceedsInt128)
	valueMatchesOnGrids(t, sim, rand.New(rand.NewSource(67)), 100, hugeSupplyToken, valuableToken)
}
