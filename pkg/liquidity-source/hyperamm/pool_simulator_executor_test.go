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
		fee := ps.feeFor(c.Dir, amtIn)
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
