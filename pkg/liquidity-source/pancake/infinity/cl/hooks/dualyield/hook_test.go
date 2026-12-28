package dualyield

import (
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/cl"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	usdt = "0x55d398326f99059ff775485246999027b3197955"
	usdc = "0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d"
)

// The sample pool 0xaa9f.. as the tracker stored it at BSC block 141624494.
func newSim(t *testing.T, hookExtra, sqrtPriceX96 string, more ...string) *cl.PoolSimulator {
	t.Helper()
	sim, err := cl.NewPoolSimulator(entity.Pool{
		Address:  "0xaa9f3a8807a34484c456ed157e5258ab6b9b4d371e77087172105a32e7f2bba8",
		SwapFee:  1,
		Exchange: valueobject.ExchangePancakeInfinityCLDualYield,
		Type:     cl.DexType,
		Reserves: entity.PoolReserves{"124054375569172683816960", "89893035867429251579904"},
		Tokens:   []*entity.PoolToken{{Address: usdt, Swappable: true}, {Address: usdc, Swappable: true}},
		Extra: `{"liquidity":214000000000000000000000000,"sqrtPriceX96":` + sqrtPriceX96 + `,"tickSpacing":1,` +
			`"tick":-8,"ticks":[{"index":-16,"liquidityGross":214000000000000000000000000,"liquidityNet":214000000000000000000000000},` +
			`{"index":4,"liquidityGross":214000000000000000000000000,"liquidityNet":-214000000000000000000000000}],"hX":` + hookExtra + strings.Join(more, "") + `}`,
		StaticExtra: `{"hsp":true,"fee":1,"tS":1,"hooks":"0x8be8c1ee2a0a401e89d681c4db05da60e49f2bac",` +
			`"params":"0x00000000000000000000000000000000000000000000000000000000000100d5"}`,
	}, valueobject.ChainIDBSC)
	require.NoError(t, err)
	return sim
}

const (
	liveExtra    = `{"b":[{"l":-16,"u":4,"L":214000000000000000000000000}]}`
	livePriceX96 = "79198089151347453841919259266"
)

func quote(sim *cl.PoolSimulator, in, out, amount string) (*pool.CalcAmtOutResult, error) {
	return sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: in, Amount: *uint256.MustFromDecimal(amount)},
		TokenOut:      out,
	})
}

// Expected values are CLQuoter.quoteExactInputSingle at the same block; "" means the quoter reverted.
func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmtOutIPoolSim(t, newSim(t, liveExtra, livePriceX96), map[int]map[int]map[string]string{
		0: {1: {
			"1000000000000000000":     "999239981762421419",
			"898930358674292515799":   "898243387669798956606",
			"88994105508754959064104": "88889517227405678011689",
			"90791966226103544095703": "", // ends below the bucket range
		}},
		1: {0: {
			"1000000000000000000":      "1000758585431574374",
			"111648938012255415435264": "111675348016276413306701",
			"125294919324864410655129": "", // ends above the bucket range
		}},
	})
}

// The input CalcAmtIn returns must buy at least the output asked for, up to the edge of the range.
func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	sim := newSim(t, liveExtra, livePriceX96)
	for _, c := range []struct{ in, out, amountOut string }{
		{usdt, usdc, "1000000000000000000"},
		{usdt, usdc, "88889517227405678011689"},
		{usdc, usdt, "111675348016276413306701"},
	} {
		amountOut := uint256.MustFromDecimal(c.amountOut)
		in, err := sim.CalcAmtIn(pool.CalcAmtInParams{
			TokenAmountOut: pool.TokenAmt{Token: c.out, Amount: *amountOut},
			TokenIn:        c.in,
		})
		require.NoError(t, err)
		res, err := quote(sim, c.in, c.out, in.TokenAmountIn.Amount.Dec())
		require.NoError(t, err)
		assert.False(t, res.TokenAmountOut.Amount.Lt(amountOut), c.amountOut)
	}
}

// Expected values are a BSC fork swap after setProtocolFee(1000 | 2000<<12): each direction pays its own fee,
// once. The tracker records it as pF = lpFee<<24 | protocolFee = 1<<24 | 8193000.
func TestHook_DirectionalProtocolFee(t *testing.T) {
	t.Parallel()
	// hX carries no fee: the fee comes from pF alone
	sim := newSim(t, `{"b":[{"l":-16,"u":4,"L":214000000000000000000000000}],"lf":1,"pf":8193000}`,
		"79198092942436583508740457681", `,"pF":24970216`)
	for _, c := range []struct{ in, out, want string }{
		{usdt, usdc, "19962953698592113800060"},
		{usdc, usdt, "19973275872788735848278"},
	} {
		res, err := quote(sim, c.in, c.out, "20000000000000000000000")
		require.NoError(t, err)
		assert.Equal(t, c.want, res.TokenAmountOut.Amount.Dec())
	}
}

func TestHook_RejectsPaused(t *testing.T) {
	t.Parallel()
	_, err := quote(newSim(t, `{"b":[{"l":-16,"u":4,"L":214000000000000000000000000}],"p":true}`, livePriceX96),
		usdt, usdc, "1000000000000000000")
	assert.ErrorIs(t, err, ErrInflowPaused)
}

func TestHook_GasCountsBucketsAhead(t *testing.T) {
	t.Parallel()
	h := &Hook{Extra: Extra{Buckets: []Bucket{{TickLower: -16, TickUpper: -10}, {TickLower: -10, TickUpper: 4},
		{TickLower: 0, TickUpper: 4}}}}
	gas := func(zeroForOne bool) int64 {
		res, err := h.BeforeSwap(&cl.BeforeSwapParams{ZeroForOne: zeroForOne, Tick: -8,
			AmountSpecified: new(uint256.Int)})
		require.NoError(t, err)
		return res.Gas
	}
	assert.EqualValues(t, baseGas+2*bucketGas, gas(true)) // the bucket above the price is behind a falling swap
	assert.EqualValues(t, baseGas+2*bucketGas, gas(false))
}

func TestHook_Ticks(t *testing.T) {
	t.Parallel()
	var h Hook
	require.NoError(t, json.Unmarshal([]byte(`{"b":[{"l":-10,"u":10,"L":5},{"l":0,"u":20,"L":7},{"l":10,"u":30,"L":5}]}`),
		&h.Extra))
	liquidity, ticks := h.Ticks(0)
	assert.EqualValues(t, 12, liquidity.Uint64()) // overlapping buckets add up
	var got [][3]int64
	for _, tick := range ticks {
		got = append(got, [3]int64{int64(tick.Index), int64(tick.LiquidityGross.Uint64()), tick.LiquidityNet.Int64()})
	}
	assert.Equal(t, [][3]int64{{-10, 5, 5}, {0, 7, 7}, {10, 10, 0}, {20, 7, -7}, {30, 5, -5}}, got)
}

// Expected values are three swaps in a row in one BSC fork block.
func TestHook_SequentialSwaps(t *testing.T) {
	t.Parallel()
	sim := newSim(t, liveExtra, "79198174615918817771193362909")
	for _, c := range []struct{ in, out, amount, want string }{
		{usdt, usdc, "30000000000000000000000", "29973064054361220499477"},
		{usdt, usdc, "30000000000000000000000", "29964665934452701350246"},
		{usdc, usdt, "50000000000000000000000", "50054170789955970524460"},
	} {
		res, err := quote(sim, c.in, c.out, c.amount)
		require.NoError(t, err)
		assert.Equal(t, c.want, res.TokenAmountOut.Amount.Dec())
		sim.UpdateState(pool.UpdateStateParams{
			TokenAmountIn:  pool.TokenAmt{Token: c.in, Amount: *uint256.MustFromDecimal(c.amount)},
			TokenAmountOut: *res.TokenAmountOut,
			SwapInfo:       res.SwapInfo,
		})
	}
}
