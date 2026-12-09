package hyperamm

import (
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// executorCapture is one pristine router.swap(DirectSwapParams) execution captured
// via eth_call + state overrides at a pinned HyperEVM block: pool state, the fee
// curve sampled in the same block, and the recipient balance delta (= swap output).
type executorCapture struct {
	Block     uint64      `json:"block"`
	R0        string      `json:"r0"`
	R1        string      `json:"r1"`
	Fp01      string      `json:"fp01"`
	Fp10      string      `json:"fp10"`
	Fees      [2][][2]any `json:"fees"`
	Dir       int         `json:"dir"`
	Amt       string      `json:"amt"`
	Out       string      `json:"out"`
	RevertAmt string      `json:"revertAmt,omitempty"`
}

func (c executorCapture) simulator(t *testing.T) *PoolSimulator {
	t.Helper()
	samples := [2][]FeeSample{}
	for d := 0; d < 2; d++ {
		for _, pt := range c.Fees[d] {
			amtStr, _ := pt[0].(string)
			fee, _ := pt[1].(float64)
			samples[d] = append(samples[d], FeeSample{
				Amount: uint256.MustFromDecimal(amtStr),
				FeeBps: uint64(fee),
			})
		}
	}
	extraB, err := json.Marshal(Extra{
		FairPriceFrom: [2]*uint256.Int{uint256.MustFromDecimal(c.Fp01), uint256.MustFromDecimal(c.Fp10)},
		RefFeeFrom:    [2]uint64{samples[0][0].FeeBps, samples[1][0].FeeBps},
		FeeSamples:    samples,
	})
	require.NoError(t, err)
	staticExtraB, err := json.Marshal(StaticExtra{SwapFeeModule: "0x8c2b31ce1f1ae032dd7a8ef883d262bba9a00eae"})
	require.NoError(t, err)
	ep := entity.Pool{
		Address:     "0x52c3b1078e5709c9e20f09962d304b33c9c1afe7",
		Exchange:    DexType,
		Type:        DexType,
		Reserves:    []string{c.R0, c.R1},
		Tokens:      []*entity.PoolToken{{Address: "0xb88339cb7199b77e23db6e890353e22632ba630f", Decimals: 6, Swappable: true}, {Address: "0x5555555555555555555555555555555555555555", Decimals: 18, Swappable: true}},
		Extra:       string(extraB),
		StaticExtra: string(staticExtraB),
		BlockNumber: c.Block,
	}
	sim, err := NewPoolSimulator(poolpkg.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	return sim
}

// TestPoolSimulator_CapEnteringSegment pins a quote inside the segment where the
// curve enters its cap (200 → 206, next sample 206). The curve is concave there,
// so the chord under-fees and over-quotes. Captured at block 53427407 on the
// keyless official RPC: fee grid, the true fee at the swap amount (206) and a
// pristine router.swap balance delta, all in one atomic multicall (same block).
// The plateau rule charges the upper fee, which IS the true fee here, so the
// quote is wei-exact; the old chord over-quoted.
func TestPoolSimulator_CapEnteringSegment(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/cap_segment.json")
	require.NoError(t, err)
	var c executorCapture
	require.NoError(t, json.Unmarshal(b, &c))
	ps := c.simulator(t)

	amt := uint256.MustFromDecimal(c.Amt)
	samples := ps.FeeSamples[c.Dir]
	var lo, hi *FeeSample
	for j := 0; j+1 < len(samples); j++ {
		if samples[j].Amount.Lt(amt) && amt.Lt(samples[j+1].Amount) {
			lo, hi = &samples[j], &samples[j+1]
			require.Less(t, j+2, len(samples), "upper point must have a next sample")
			assert.Equal(t, hi.FeeBps, samples[j+2].FeeBps, "upper point must be on the plateau")
			break
		}
	}
	require.NotNil(t, lo, "amount must sit strictly inside a segment")
	require.Greater(t, hi.FeeBps, lo.FeeBps, "segment must be rising into the cap")

	fee, err := ps.feeFor(c.Dir, amt)
	require.NoError(t, err)
	assert.Equal(t, hi.FeeBps, fee, "cap-entering segment must charge the upper fee")

	res, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: ps.GetTokens()[c.Dir], Amount: amt.ToBig()},
		TokenOut:      ps.GetTokens()[1-c.Dir],
	})
	require.NoError(t, err)
	chainOut, ok := new(big.Int).SetString(c.Out, 10)
	require.True(t, ok)
	assert.LessOrEqual(t, res.TokenAmountOut.Amount.Cmp(chainOut), 0, "quote must not over-quote router.swap")
	assert.Equal(t, c.Out, res.TokenAmountOut.Amount.String(), "plateau fee is the true fee: wei-exact")
}

// TestPoolSimulator_SameDirectionReuse pins two same-direction router.swap runs
// from the same holder in ONE multicall at block 53434223 (testdata/reuse.json,
// _brief/src/r5_reuse_cap.py): a = maxIn/2 then b = maxIn/4, both grid knots.
// The second swap pays fee(a+b) = 206 on the pristine curve, NOT fee(b) = 14:
// the chain charges the cumulative gross input per direction within the block.
// UpdateBalance must therefore carry the consumed input into the next fee lookup.
func TestPoolSimulator_SameDirectionReuse(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/reuse.json")
	require.NoError(t, err)
	var c executorCapture
	require.NoError(t, json.Unmarshal(b, &c))
	var x struct {
		Amt2  string `json:"amt2"`
		Out2  string `json:"out2"`
		FeeAB uint64 `json:"feeAB"`
	}
	require.NoError(t, json.Unmarshal(b, &x))
	ps := c.simulator(t)
	tokenIn, tokenOut := ps.GetTokens()[c.Dir], ps.GetTokens()[1-c.Dir]

	swap := func(ps *PoolSimulator, in, out int, amt *big.Int) *poolpkg.CalcAmountOutResult {
		t.Helper()
		res, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
			TokenAmountIn: poolpkg.TokenAmount{Token: ps.GetTokens()[in], Amount: amt},
			TokenOut:      ps.GetTokens()[out],
		})
		require.NoError(t, err)
		ps.UpdateBalance(poolpkg.UpdateBalanceParams{
			TokenAmountIn:  poolpkg.TokenAmount{Token: ps.GetTokens()[in], Amount: amt},
			TokenAmountOut: *res.TokenAmountOut,
			Fee:            *res.Fee,
			SwapInfo:       res.SwapInfo,
		})
		return res
	}

	amtA, ok := new(big.Int).SetString(c.Amt, 10)
	require.True(t, ok)
	amtB, ok := new(big.Int).SetString(x.Amt2, 10)
	require.True(t, ok)
	chainOut2, ok := new(big.Int).SetString(x.Out2, 10)
	require.True(t, ok)

	// Pristine first swap is wei-exact at the fee(a) knot.
	pristineFeeB, err := ps.feeFor(c.Dir, uint256.MustFromDecimal(x.Amt2))
	require.NoError(t, err)
	clone := ps.CloneState().(*PoolSimulator)
	res1 := swap(ps, c.Dir, 1-c.Dir, amtA)
	assert.Equal(t, c.Out, res1.TokenAmountOut.Amount.String())

	// An opposite-direction swap in between must NOT reset the consumed input.
	swap(ps, 1-c.Dir, c.Dir, ps.FeeSamples[1-c.Dir][1].Amount.ToBig())

	// Second same-direction swap pays fee(consumed+amount) = fee(a+b), wei-exact.
	fee, err := ps.feeFor(c.Dir, uint256.MustFromDecimal(x.Amt2))
	require.NoError(t, err)
	assert.Equal(t, x.FeeAB, fee, "fee lookup must use consumed+amount")
	res2, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: amtB},
		TokenOut:      tokenOut,
	})
	require.NoError(t, err)
	assert.LessOrEqual(t, res2.TokenAmountOut.Amount.Cmp(chainOut2), 0, "must not over-quote router.swap")
	assert.Equal(t, x.Out2, res2.TokenAmountOut.Amount.String(), "second swap pays fee(a+b): wei-exact")

	// The clone taken before the swaps must not see the consumed input.
	feeClone, err := clone.feeFor(c.Dir, uint256.MustFromDecimal(x.Amt2))
	require.NoError(t, err)
	assert.Equal(t, pristineFeeB, feeClone, "CloneState must not share consumed state")
}

// TestPoolSimulator_ExecutorPath pins quotes against the call the executor really
// makes: HyperAMMSwapRouter.swap(DirectSwapParams), measured as the recipient's
// balance delta, one pristine swap per pinned block (single_runs at blocks
// 53421321..53421333; on-chain binary-search fill boundaries at 53422720/53422727
// where amt succeeds and amt+1 reverts InsufficientLiquidity).
func TestPoolSimulator_ExecutorPath(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/executor.json")
	require.NoError(t, err)
	var caps []executorCapture
	require.NoError(t, json.Unmarshal(b, &caps))
	require.Len(t, caps, 8)

	for _, c := range caps {
		ps := c.simulator(t)
		tokenIn, tokenOut := ps.GetTokens()[c.Dir], ps.GetTokens()[1-c.Dir]
		amt := new(big.Int)
		_, ok := amt.SetString(c.Amt, 10)
		require.True(t, ok)

		res, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
			TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: amt},
			TokenOut:      tokenOut,
		})
		require.NoError(t, err, "block %d dir %d amt %s", c.Block, c.Dir, c.Amt)
		assert.Equal(t, c.Out, res.TokenAmountOut.Amount.String(),
			"block %d dir %d amt %s: executor balance delta", c.Block, c.Dir, c.Amt)

		si, ok := res.SwapInfo.(SwapInfo)
		require.True(t, ok)
		amtIn := uint256.MustFromDecimal(c.Amt)
		fee, err := ps.feeFor(c.Dir, amtIn)
		require.NoError(t, err)
		wantNet := big256.MulDivDown(new(uint256.Int), amtIn, big256.UBasisPoint,
			new(uint256.Int).Add(big256.UBasisPoint, uint256.NewInt(fee)))
		assert.True(t, si.AmountInAfterFee.Eq(wantNet), "SwapInfo net input")

		if c.RevertAmt != "" {
			hi := new(big.Int)
			_, ok := hi.SetString(c.RevertAmt, 10)
			require.True(t, ok)
			_, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
				TokenAmountIn: poolpkg.TokenAmount{Token: tokenIn, Amount: hi},
				TokenOut:      tokenOut,
			})
			assert.ErrorIs(t, err, ErrInsufficientReserve,
				"block %d dir %d amt+1 %s must not fill", c.Block, c.Dir, c.RevertAmt)
		}
	}
}
