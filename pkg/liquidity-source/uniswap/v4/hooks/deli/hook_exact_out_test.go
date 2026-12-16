package deli

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// CalcAmtIn with wBLT in returns the smallest input whose exact-input swap pays the amount out, and leaves the gauges
// where that swap does. It refuses the amounts whose swap the gauges revert.
func TestHook_CalcAmtInInvertsExactIn(t *testing.T) {
	t.Parallel()
	f := loadChainFixture(t)
	// At this size some pools are nearly drained, where the pool itself rounds many inputs to one output.
	const drains = "20000000000000000000000"
	var quoted, refused int
	for _, p := range f.Pools {
		for _, hookExtra := range []string{"", track(t, newFakeNode(f), f, p, "", nil)} {
			sim := p.sim(t, hookExtra)
			wbltIn := 0
			if p.token(1) == wBLT {
				wbltIn = 1
			}
			in, out := p.token(wbltIn), p.token(1-wbltIn)
			exactIn := func(amount *uint256.Int) (*pool.CalcAmtOutResult, error) {
				return sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *amount}, TokenOut: out})
			}
			for _, sell := range []string{"1000000000000000", "1234567890123456789", "100000000000000000000", drains} {
				paid, errIn := exactIn(uint256.MustFromDecimal(sell))
				if errIn != nil && hookExtra != "" { // the amount the pool pays without its gauges
					var err error
					sell := uint256.MustFromDecimal(sell)
					if paid, err = p.sim(t, "").CalcAmtOut(pool.CalcAmtOutParams{
						TokenAmountIn: pool.TokenAmt{Token: in, Amount: *sell}, TokenOut: out}); err != nil {
						continue
					}
				} else if errIn != nil {
					continue
				}
				want := paid.TokenAmountOut
				got, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: *want, TokenIn: in})
				if errIn != nil {
					assert.ErrorIs(t, err, ErrGaugeLiquidity, "%s sell %s", p.Address[:10], sell)
					refused++
					continue
				}
				require.NoError(t, err, "%s sell %s", p.Address[:10], sell)
				quoted++
				back, err := exactIn(&got.TokenAmountIn.Amount)
				require.NoError(t, err)
				assert.False(t, back.TokenAmountOut.Amount.Lt(&want.Amount), "%s sell %s pays less", p.Address[:10], sell)
				assert.Equal(t, back.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo, got.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo)
				if sell == drains {
					continue
				}
				less, err := exactIn(new(uint256.Int).SubUint64(&got.TokenAmountIn.Amount, 1))
				require.NoError(t, err)
				assert.True(t, less.TokenAmountOut.Amount.Lt(&want.Amount), "%s sell %s is not the smallest", p.Address[:10], sell)
			}
		}
	}
	assert.Positive(t, quoted)
	assert.Positive(t, refused)
}

// The wBLT-out fee depends on the input, which the hook cannot solve for from the amount out.
func TestHook_CalcAmtInRefusesWBLTOut(t *testing.T) {
	t.Parallel()
	for _, wbltToken0 := range []bool{true, false} {
		hook := &Hook{FeeTier: uint256.NewInt(3000), isWBTLToken0: wbltToken0}
		params := &uniswapv4.BeforeSwapParams{ZeroForOne: !wbltToken0, AmountSpecified: uint256.NewInt(1000)}
		_, err := hook.BeforeSwap(params)
		assert.ErrorIs(t, err, ErrExactOut)
		params.CalcOut = true
		_, err = hook.BeforeSwap(params)
		assert.NoError(t, err)
	}
}

func TestHook_CalcAmtInRefusesWholeFee(t *testing.T) {
	t.Parallel()
	hook := &Hook{FeeTier: uint256.NewInt(1_000_000), isWBTLToken0: true}
	_, err := hook.BeforeSwap(&uniswapv4.BeforeSwapParams{ZeroForOne: true, AmountSpecified: uint256.NewInt(1000)})
	assert.ErrorIs(t, err, ErrInvalidFee)
}
