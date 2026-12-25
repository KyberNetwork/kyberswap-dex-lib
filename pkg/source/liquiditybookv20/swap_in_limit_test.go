package liquiditybookv20

import (
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"slices"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// uncached is a copy of s without swap-in limits: it walks the bins for every quote, as before them.
func uncached(s *PoolSimulator) *PoolSimulator {
	c := *s
	c.Info.Reserves = slices.Clone(s.Info.Reserves)
	c.swapInLimits = [2]*uint256.Int{}
	return &c
}

func quoteLB(s *PoolSimulator, tokenIn, tokenOut string, amount *big.Int) (*testutil.CalcAmountOutResult, error) {
	return newFeeSim(s).CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: new(big.Int).Set(amount)},
		TokenOut:      tokenOut,
	})
}

// fullSwapIn is what a swap that crosses every bin takes in, added up bin by bin outside getSwapOut: each
// non-empty bin's full amount and its fee, with the fee parameters moving as they do in a swap.
func fullSwapIn(t *testing.T, s *PoolSimulator, swapForY bool) *big.Int {
	t.Helper()
	fp := s.feeParams
	fp.updateVariableFeeParameters(s.blockTimestamp, s.activeBinID)
	total := new(big.Int)
	for id := s.activeBinID; ; {
		idx, err := s.findBinArrIndex(id)
		require.NoError(t, err)
		if bin := s.bins[idx]; !bin.isEmptyForSwap(!swapForY) {
			in, _, fee, _, err := bin.getAmounts(&fp, id, swapForY, big256.UMax)
			require.NoError(t, err)
			total.Add(total, in.ToBig()).Add(total, fee.ToBig())
		}
		next, err := s.getNextNonEmptyBin(swapForY, id)
		if err != nil {
			return total
		}
		id = next
	}
}

func requireSameQuote(t *testing.T, want, got *testutil.CalcAmountOutResult, wantErr, gotErr error, msg string) {
	t.Helper()
	require.Equal(t, wantErr, gotErr, msg)
	if wantErr != nil {
		return
	}
	require.Zero(t, want.TokenAmountOut.Amount.Cmp(got.TokenAmountOut.Amount), msg)
	require.Zero(t, want.Fee.Amount.Cmp(got.Fee.Amount), msg)
	require.Equal(t, want.Gas, got.Gas, msg)
	require.Equal(t, want.SwapInfo, got.SwapInfo, msg)
}

// A swap that asks more than crossing every bin takes fails with ErrNotFoundBinID, and getSwapOut says so without
// walking the bins when it has the limit. Through 30 random swaps, with the limits of each state set as
// NewPoolSimulator sets them, every quote in both directions, from 1 wei to far past the limit and at the limit
// itself, must match a copy that walks the bins every time: same amount out, fee, gas, swap info and error. The
// limit must be the one added up bin by bin, and a swap must clear it.
func TestSwapInLimitQuotesMatchTheWalk(t *testing.T) {
	sim := initPoolSimulator()
	ref := uncached(sim)
	tokens := sim.Info.Tokens
	rng := rand.New(rand.NewSource(1))
	huge := new(big.Int).Lsh(big.NewInt(1), 200)

	for swap := range 30 {
		sim.swapInLimits = [2]*uint256.Int{sim.swapInLimit(false), sim.swapInLimit(true)}
		for in := range 2 {
			tokenIn, tokenOut, swapForY := tokens[in], tokens[1-in], in == 0
			limit := fullSwapIn(t, sim, swapForY)
			require.Zero(t, limit.Cmp(sim.swapInLimits[b2i(swapForY)].ToBig()), "swap %d, in %d", swap, in)
			amounts := []*big.Int{huge, big.NewInt(1), new(big.Int).Div(limit, big.NewInt(3)),
				new(big.Int).Sub(limit, big.NewInt(1)), limit, new(big.Int).Add(limit, big.NewInt(1)),
				new(big.Int).Add(new(big.Int).Lsh(limit, 1), big.NewInt(7))}
			for k, amount := range amounts {
				if amount.Sign() <= 0 {
					continue
				}
				want, wantErr := quoteLB(ref, tokenIn, tokenOut, amount)
				got, gotErr := quoteLB(sim, tokenIn, tokenOut, amount)
				requireSameQuote(t, want, got, wantErr, gotErr, fmt.Sprintf("swap %d, token in %d, amount %d", swap, in, k))
				if k == 0 {
					require.ErrorIs(t, gotErr, ErrNotFoundBinID)
				}
			}
			_, err := quoteLB(sim, tokenIn, tokenOut, limit)
			require.NoError(t, err, "the limit itself is a full swap: swap %d, in %d", swap, in)
		}

		in := rng.Intn(2)
		limit := fullSwapIn(t, sim, in == 0)
		amount := new(big.Int).Div(new(big.Int).Mul(limit, big.NewInt(1+rng.Int63n(500))), big.NewInt(1000))
		if amount.Sign() <= 0 {
			continue
		}
		for _, s := range []*PoolSimulator{sim, ref} {
			res, err := quoteLB(s, tokens[in], tokens[1-in], amount)
			require.NoError(t, err)
			newFeeSim(s).UpdateBalance(testutil.UpdateBalanceParams{
				TokenAmountIn:  pool.TokenAmount{Token: tokens[in], Amount: amount},
				TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo,
			})
		}
		require.Equal(t, [2]*uint256.Int{}, sim.swapInLimits)
	}
}

// b2i is the swapInLimits index of a direction.
func b2i(swapForY bool) int {
	if swapForY {
		return 1
	}
	return 0
}

// getSwapOut must fail at once on an amount over the limit it holds: with a limit planted below an amount that
// would swap, the quote fails, though the bins could take it.
func TestSwapInLimitIsUsed(t *testing.T) {
	sim := initPoolSimulator()
	tokenIn, tokenOut := sim.Info.Tokens[0], sim.Info.Tokens[1]
	amount, _ := new(big.Int).SetString("80000000000000000000", 10)
	_, err := quoteLB(sim, tokenIn, tokenOut, amount)
	require.NoError(t, err)

	sim.swapInLimits[1] = uint256.MustFromBig(new(big.Int).Sub(amount, big.NewInt(1)))
	_, err = quoteLB(sim, tokenIn, tokenOut, amount)
	require.ErrorIs(t, err, ErrNotFoundBinID)
}

// A swap one way adds liquidity the other way. After one, the other way's old limit is too low, and an amount
// between it and the new one swaps: UpdateBalance must not keep the old limit.
func TestSwapInLimitClearedByUpdateBalance(t *testing.T) {
	sim := initPoolSimulator()
	x, y := sim.Info.Tokens[0], sim.Info.Tokens[1]
	require.NotNil(t, sim.swapInLimits[0])
	oldLimit := sim.swapInLimits[0].ToBig()

	amount := new(big.Int).Div(fullSwapIn(t, sim, true), big.NewInt(2))
	res, err := quoteLB(sim, x, y, amount)
	require.NoError(t, err)
	newFeeSim(sim).UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: x, Amount: amount},
		TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})

	newLimit := fullSwapIn(t, sim, false)
	require.Positive(t, newLimit.Cmp(oldLimit))
	between := new(big.Int).Add(oldLimit, big.NewInt(1))
	want, wantErr := quoteLB(uncached(sim), y, x, between)
	require.NoError(t, wantErr)
	got, gotErr := quoteLB(sim, y, x, between)
	requireSameQuote(t, want, got, wantErr, gotErr, "between the old limit and the new one")
}

// Quotes run concurrently on one simulator and its clones, so none may write to it: after quotes in both
// directions, under and over the limits, on it and on its clones, it must equal a simulator built anew. After a
// swap, when it has no limits, quotes must not bring them back.
func TestQuotesDoNotWriteToTheSimulator(t *testing.T) {
	sim, fresh := initPoolSimulator(), initPoolSimulator()
	x, y := sim.Info.Tokens[0], sim.Info.Tokens[1]
	huge := new(big.Int).Lsh(big.NewInt(1), 200)
	quoteAll := func() {
		_, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
			for _, s := range []*PoolSimulator{sim, sim.CloneState().(*PoolSimulator)} {
				for _, pair := range [][2]string{{x, y}, {y, x}} {
					if _, err := quoteLB(s, pair[0], pair[1], huge); !errors.Is(err, ErrNotFoundBinID) {
						return nil, fmt.Errorf("over the limit: %w", err)
					}
				}
			}
			return quoteLB(sim, x, y, big.NewInt(1e18))
		})
		require.NoError(t, err)
	}

	quoteAll()
	require.Equal(t, fresh, sim)

	amount := new(big.Int).Div(fullSwapIn(t, sim, true), big.NewInt(2))
	for _, s := range []*PoolSimulator{sim, fresh} {
		res, err := quoteLB(s, x, y, amount)
		require.NoError(t, err)
		newFeeSim(s).UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: x, Amount: amount},
			TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
	}
	quoteAll()
	require.Equal(t, fresh, sim)
}

// A bin's price is cached by bin step and id, and shared by every quote: it must be the price calcPriceFromID
// finds, cold and warm, for every bin step and far from 2^23 both ways (where pow fails, the same error), and no
// quote may write to it.
func TestBinPriceCacheMatchesCalcPriceFromID(t *testing.T) {
	var ids []uint32
	for _, off := range []int64{0, 1, 7, 100, 1234, 50_000, 400_000, 1 << 19, 1<<23 - 1} {
		ids = append(ids, uint32(realIDShift+off), uint32(realIDShift-off))
	}
	ids = append(ids, 1<<24-1)
	for _, binStep := range []uint16{1, 2, 5, 10, 15, 20, 25, 50, 100} {
		for _, id := range ids {
			want, wantErr := calcPriceFromID(id, binStep)
			for range 2 {
				got, err := getPriceFromID(id, binStep)
				require.Equal(t, wantErr, err, "bin step %d, id %d", binStep, id)
				if wantErr == nil {
					require.Zero(t, want.Cmp(got), "bin step %d, id %d", binStep, id)
				}
			}
		}
	}

	sim := initPoolSimulator()
	for _, amount := range []string{"1", "1000000000000000000", "80000000000000000000", "1" + "000000000000000000000000000"} {
		a, _ := new(big.Int).SetString(amount, 10)
		_, _ = quoteLB(sim, sim.Info.Tokens[0], sim.Info.Tokens[1], a)
		_, _ = quoteLB(sim, sim.Info.Tokens[1], sim.Info.Tokens[0], a)
	}
	for _, bin := range sim.bins {
		want, err := calcPriceFromID(bin.ID, sim.feeParams.BinStep)
		require.NoError(t, err)
		got, err := getPriceFromID(bin.ID, sim.feeParams.BinStep)
		require.NoError(t, err)
		require.Zero(t, want.Cmp(got), "bin %d", bin.ID)
	}
}

// feeSim is LegacySim plus the fee, which native results do not carry.
type feeSim struct {
	testutil.LegacySim
	sim *PoolSimulator
}

func newFeeSim(sim *PoolSimulator) feeSim { return feeSim{testutil.LegacySim{IPoolSim: sim}, sim} }

func (s feeSim) CalcAmountOut(params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	res, err := s.LegacySim.CalcAmountOut(params)
	if err != nil {
		return nil, err
	}
	swap, err := s.sim.getSwapOut(uint256.MustFromBig(params.TokenAmountIn.Amount),
		params.TokenAmountIn.Token == s.sim.Info.Tokens[0])
	if err != nil {
		return nil, err
	}
	res.Fee.Amount = swap.Fee.ToBig()
	return res, nil
}
