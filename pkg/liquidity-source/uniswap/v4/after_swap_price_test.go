package uniswapv4

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type afterPriceSpyHook struct {
	*BaseHook
	after *uint256.Int
}

func (h *afterPriceSpyHook) CloneState() Hook { return h }

func (h *afterPriceSpyHook) AfterSwap(params *AfterSwapParams) (*AfterSwapResult, error) {
	h.after = params.SqrtPriceX96After
	return h.BaseHook.AfterSwap(params)
}

// AfterSwap gets the price the pool holds once the swap is applied, in both swap modes.
func TestAfterSwap_SqrtPriceX96After(t *testing.T) {
	t.Parallel()
	sim, err := NewPoolSimulator(entity.Pool{
		Address: "0xpool", SwapFee: 3000, Exchange: "uniswap-v4", Type: "uniswap-v4",
		Reserves: entity.PoolReserves{"1000000000000000000", "1000000000000000000"},
		Tokens: []*entity.PoolToken{{Address: "0xa", Decimals: 18, Swappable: true},
			{Address: "0xb", Decimals: 18, Swappable: true}},
		Extra:       `{"liquidity":1000000000000000000,"sqrtPriceX96":79228162514264337593543950336,"tickSpacing":60,"tick":0,"ticks":[{"index":-6000,"liquidityGross":1000000000000000000,"liquidityNet":1000000000000000000},{"index":6000,"liquidityGross":1000000000000000000,"liquidityNet":-1000000000000000000}]}`,
		StaticExtra: `{"0x0":[false,false],"fee":3000,"tS":60,"hooks":"0x0000000000000000000000000000000000000000"}`,
	}, 1)
	require.NoError(t, err)
	spy := &afterPriceSpyHook{BaseHook: &BaseHook{}}
	sim.hook = spy
	sim.staticExtra.HooksAddress[19] = 1 << AfterSwap

	out, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: "0xa", Amount: *uint256.NewInt(1e15)}, TokenOut: "0xb"})
	require.NoError(t, err)
	require.NotNil(t, spy.after)
	assert.True(t, spy.after.Lt(&sim.V3Pool.SqrtRatioX96))
	cloned := sim.CloneState().(*PoolSimulator)
	cloned.UpdateState(pool.UpdateStateParams{TokenAmountIn: pool.TokenAmt{Token: "0xa", Amount: *uint256.NewInt(1e15)},
		TokenAmountOut: *out.TokenAmountOut, SwapInfo: out.SwapInfo})
	assert.Equal(t, cloned.V3Pool.SqrtRatioX96.String(), spy.after.String())

	in, err := sim.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: "0xa", Amount: *uint256.NewInt(1e15)}, TokenIn: "0xb"})
	require.NoError(t, err)
	assert.Equal(t, in.SwapInfo.(SwapInfo).NextStateSqrtRatioX96, spy.after)
	assert.True(t, spy.after.Gt(&sim.V3Pool.SqrtRatioX96))
}
