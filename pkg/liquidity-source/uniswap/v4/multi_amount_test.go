package uniswapv4

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// multiGrid is 1 × 1.25^k up to 1e40, then 2^255 and 2^256-1.
func multiGrid() []uint256.Int {
	var out []uint256.Int
	for x := 1.0; x < 1e40; x *= 1.25 {
		a, _ := new(big.Float).SetFloat64(math.Floor(x)).Int(nil)
		u := *uint256.MustFromBig(a)
		if len(out) == 0 || u.Gt(&out[len(out)-1]) {
			out = append(out, u)
		}
	}
	var half, top uint256.Int
	half.Lsh(uint256.NewInt(1), 255)
	top.SetAllOne()
	return append(out, half, top)
}

func amountString(a *pool.TokenAmt) string {
	if a == nil {
		return "nil"
	}
	return fmt.Sprintf("%s:%s:%v", a.Token, a.Amount.Dec(), a.AmountUsd)
}

// resultString is everything a CalcAmtOut result says, pointers followed.
func resultString(r *pool.CalcAmtOutResult) string {
	s := fmt.Sprintf("out %s rest %s gas %d", amountString(r.TokenAmountOut),
		amountString(r.RemainingTokenAmountIn), r.Gas)
	si, ok := r.SwapInfo.(SwapInfo)
	if !ok {
		return s + fmt.Sprintf(" info %T", r.SwapInfo)
	}
	few := "nil"
	if si.FewReserve != nil {
		few = si.FewReserve.Dec()
	}
	return s + fmt.Sprintf(" info rest %v price %v liq %s tick %d hook %v few %s/%d taxed %v/%v", si.RemainingAmountIn,
		si.NextStateSqrtRatioX96, si.NextStateLiquidity.Dec(), si.NextStateTickCurrent, si.HookSwapInfo, few,
		si.FewIdx, si.EffectiveAmountIn, si.GrossAmountOut)
}

// checkMulti quotes amounts with CalcAmtOuts and each with CalcAmtOut, and fails on any difference; it
// returns how many quoted without an error.
func checkMulti(t *testing.T, sim *PoolSimulator, tokenIn, tokenOut string, amounts []uint256.Int, what string) int {
	t.Helper()
	param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokenIn}, TokenOut: tokenOut}
	quotes, err := sim.CalcAmtOuts(param, amounts)
	require.NoError(t, err, what)
	require.Len(t, quotes, len(amounts), what)
	ok := 0
	for i, a := range amounts {
		param.TokenAmountIn.Amount = a
		want, werr := sim.CalcAmtOut(param)
		got, gerr := quotes[i].Result, quotes[i].Err
		if (werr == nil) != (gerr == nil) || werr != nil && (werr.Error() != gerr.Error() || !errors.Is(gerr, werr)) {
			t.Fatalf("%s %s->%s x %s: err %v, want %v", what, tokenIn, tokenOut, a.Dec(), gerr, werr)
		} else if werr != nil {
			require.Nil(t, got, what)
			continue
		}
		ok++
		if g, w := resultString(got), resultString(want); g != w {
			t.Fatalf("%s %s->%s x %s:\n got  %s\n want %s", what, tokenIn, tokenOut, a.Dec(), g, w)
		}
	}
	return ok
}

func samplePool(t *testing.T, chainID valueobject.ChainID, native [2]bool) *PoolSimulator {
	t.Helper()
	var poolEnt entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolData), &poolEnt))
	var se map[string]any
	require.NoError(t, json.Unmarshal([]byte(poolEnt.StaticExtra), &se))
	se["0x0"] = native
	b, err := json.Marshal(se)
	require.NoError(t, err)
	poolEnt.StaticExtra = string(b)
	sim, err := NewPoolSimulator(poolEnt, chainID)
	require.NoError(t, err)
	return sim
}

// bothWays checks both directions of sim's two tokens and requires some quotes to succeed.
func bothWays(t *testing.T, sim *PoolSimulator, what string) {
	t.Helper()
	tokens := sim.GetTokens()
	ok := 0
	for _, d := range [][2]string{{tokens[0], tokens[1]}, {tokens[1], tokens[0]}} {
		ok += checkMulti(t, sim, d[0], d[1], multiGrid(), what)
	}
	require.Positive(t, ok, what)
}

func TestCalcAmtOutsMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	bothWays(t, samplePool(t, valueobject.ChainIDEthereum, [2]bool{}), "sample")
	bothWays(t, samplePool(t, valueobject.ChainIDArc, [2]bool{true, false}), "arc native in 0")
	bothWays(t, samplePool(t, valueobject.ChainIDArc, [2]bool{false, true}), "arc native in 1")
	bothWays(t, newProtocolFeeTestPool(t, Slot0Data{ProtocolFee: packProtocolFee(400, 1000), LpFee: 3000}, 3000,
		common.Address{}, nil), "protocol fee")
	bothWays(t, taxPool(t, ""), "tax fixture untaxed")
}

// Inputs past int128, and outputs past it on a deep pool, are ErrAmountExceedsInt128 one by one and at once.
func TestCalcAmtOutsInt128(t *testing.T) {
	t.Parallel()
	sim := newHugeSupplyPool(t)
	refused := 0
	for _, d := range [][2]string{{hugeSupplyToken, valuableToken}, {valuableToken, hugeSupplyToken}} {
		amounts := multiGrid()
		n := checkMulti(t, sim, d[0], d[1], amounts, "int128")
		require.Positive(t, n)
		param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: d[0]}, TokenOut: d[1]}
		quotes, err := sim.CalcAmtOuts(param, amounts)
		require.NoError(t, err)
		for _, q := range quotes {
			if errors.Is(q.Err, ErrAmountExceedsInt128) {
				refused++
			}
		}
	}
	require.Positive(t, refused, "the grid reaches the int128 bound")
}

// The swaps the walk does not cover are CalcAmtOut's own: a Few wrap pool, a token a wrapper wraps into the
// pool's, a foreign token, a pool whose hook acts on the swap, and a token with a transfer tax.
func TestCalcAmtOutsFallsBack(t *testing.T) {
	t.Parallel()
	few := newFewTestPool(t, `[132281398554,500000000000]`)
	for _, d := range [][2]string{{fewTestFwUSDC, fewTestFwUSDT}, {fewTestFwUSDT, fewTestFwUSDC},
		{fewTestUSDT, fewTestFwUSDC}, {fewTestUSDT, fewTestUSDC}, {fewTestFwUSDT, fewTestUSDC}} {
		checkMulti(t, few, d[0], d[1], multiGrid(), "few "+d[0][:6]+"->"+d[1][:6])
	}
	// The pool a Few token wraps through caps the unwrap of its own input by the tracked reserve.
	wrapPool := newFewTestPool(t, `[132281398554,500000000000]`)
	wrapPool.fewWrapperIdx = 0
	checkMulti(t, wrapPool, fewTestFwUSDC, fewTestFwUSDT, multiGrid(), "few wrap pool")
	capped, err := wrapPool.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: fewTestFwUSDC, Amount: *uint256.NewInt(2 * fewTestFwUSDCReserve)},
		TokenOut:      fewTestFwUSDT})
	free, ferr := newFewTestPool(t, `[132281398554,500000000000]`).CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: fewTestFwUSDC, Amount: *uint256.NewInt(2 * fewTestFwUSDCReserve)},
		TokenOut:      fewTestFwUSDT})
	require.NoError(t, ferr)
	require.False(t, err == nil && resultString(capped) == resultString(free), "the wrap pool quotes differently")

	sample := samplePool(t, valueobject.ChainIDEthereum, [2]bool{})
	checkMulti(t, sample, "0x00000000000000000000000000000000000000ff", sample.GetTokens()[0], multiGrid(), "foreign")
	checkMulti(t, sample, sample.GetTokens()[0], sample.GetTokens()[0], multiGrid(), "same token")

	hooked := samplePool(t, valueobject.ChainIDEthereum, [2]bool{})
	h := &countingHook{}
	hooked.hook = h
	tokens := hooked.GetTokens()
	amounts := multiGrid()
	checkMulti(t, hooked, tokens[0], tokens[1], amounts, "hook")
	require.Equal(t, 2*len(amounts), h.calls, "each amount through the hook, for CalcAmtOuts and CalcAmtOut")

	// a sell tax on one token and a buy tax on it: both directions are taxed
	taxed := taxPool(t, mPendleTaxed)
	require.Positive(t, checkMulti(t, taxed, taxPoolMPendle, taxPoolUSDC, multiGrid(), "sell taxed"))
	require.Positive(t, checkMulti(t, taxed, taxPoolUSDC, taxPoolMPendle, multiGrid(), "buy taxed"))
	quotes, err := taxed.CalcAmtOuts(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: taxPoolMPendle},
		TokenOut: taxPoolUSDC}, []uint256.Int{*uint256.NewInt(1e15)})
	require.NoError(t, err)
	require.NoError(t, quotes[0].Err)
	require.NotNil(t, quotes[0].Result.SwapInfo.(SwapInfo).EffectiveAmountIn, "the tax applies")
}

// countingHook takes a tenth of a percent of the input in beforeSwap and counts its calls.
type countingHook struct {
	*BaseHook
	calls int
}

func (h *countingHook) CanBeforeSwap(common.Address) bool { return true }
func (h *countingHook) BeforeSwap(p *BeforeSwapParams) (*BeforeSwapResult, error) {
	h.calls++
	return &BeforeSwapResult{DeltaSpecified: new(uint256.Int).Div(p.AmountSpecified, uint256.NewInt(1000)),
		DeltaUnspecified: new(uint256.Int)}, nil
}

func TestCalcAmtOutsInvalidAmounts(t *testing.T) {
	t.Parallel()
	sim := samplePool(t, valueobject.ChainIDEthereum, [2]bool{})
	param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: sim.GetTokens()[0]},
		TokenOut: sim.GetTokens()[1]}
	quotes, err := sim.CalcAmtOuts(param, []uint256.Int{*uint256.NewInt(2), *uint256.NewInt(1)})
	require.ErrorIs(t, err, pool.ErrInvalidAmountsIn)
	require.Nil(t, quotes)
}

// On Arc a native input is scaled up by 1e12 before the v3 math: an input whose scale passes 2^256 is ErrOverflow,
// and so is every larger one.
func TestCalcAmtOutsArcScaleOverflow(t *testing.T) {
	t.Parallel()
	sim := samplePool(t, valueobject.ChainIDArc, [2]bool{true, false})
	tokens := sim.GetTokens()
	var edge, past uint256.Int
	edge.SetAllOne()
	edge.Div(&edge, uint256.NewInt(1e12)) // the largest input that scales without overflow
	past.AddUint64(&edge, 1)
	amounts := []uint256.Int{*uint256.NewInt(1e6), edge, past, past, *new(uint256.Int).SetAllOne()}
	require.Positive(t, checkMulti(t, sim, tokens[0], tokens[1], amounts, "arc overflow"))
	quotes, err := sim.CalcAmtOuts(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokens[0]},
		TokenOut: tokens[1]}, amounts)
	require.NoError(t, err)
	for _, q := range quotes[2:] {
		require.ErrorIs(t, q.Err, uniswapv3.ErrOverflow)
	}
}

// The v4 simulator's own CalcAmtOuts is the one used, not the embedded v3 simulator's: on Arc a native input is
// scaled before the v3 math, which the v3 simulator's would miss.
func TestCalcAmtOutsOwnNotEmbedded(t *testing.T) {
	t.Parallel()
	sim := samplePool(t, valueobject.ChainIDArc, [2]bool{true, false})
	require.Equal(t, pool.IPoolSim(sim), sim.MultiAmtOutSimulator())
	require.NotEqual(t, pool.IPoolSim(sim), sim.PoolSimulator.MultiAmtOutSimulator())
	tokens := sim.GetTokens()
	amounts := multiGrid()[100:200]
	quotes, err := pool.CalcAmtOuts(context.Background(), sim, tokens[0], tokens[1], nil, amounts)
	require.NoError(t, err)
	inner, err := sim.PoolSimulator.CalcAmtOuts(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: tokens[0]}, TokenOut: tokens[1]}, amounts)
	require.NoError(t, err)
	differ := 0
	for i, a := range amounts {
		want, werr := sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: tokens[0], Amount: a}, TokenOut: tokens[1]})
		require.Equal(t, werr == nil, quotes[i].Err == nil)
		if werr == nil {
			require.Equal(t, resultString(want), resultString(quotes[i].Result))
			if inner[i].Err != nil || !reflect.DeepEqual(inner[i].Result.TokenAmountOut.Amount, want.TokenAmountOut.Amount) {
				differ++
			}
		}
	}
	require.Positive(t, differ, "the embedded simulator's quotes are not the v4 ones here")
}

func BenchmarkCalcAmtOuts140(b *testing.B) {
	t := &testing.T{}
	sim := samplePool(t, valueobject.ChainIDEthereum, [2]bool{})
	tokens := sim.GetTokens()
	amounts := make([]uint256.Int, 140)
	x := 1e12
	for i := range amounts {
		a, _ := new(big.Float).SetFloat64(x).Int(nil)
		amounts[i] = *uint256.MustFromBig(a)
		x *= 1.3
	}
	for _, d := range [][2]string{{tokens[0], tokens[1]}, {tokens[1], tokens[0]}} {
		param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: d[0]}, TokenOut: d[1]}
		name := strings.Join([]string{d[0][:6], d[1][:6]}, "->")
		b.Run(name+"/one-by-one", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, a := range amounts {
					param.TokenAmountIn.Amount = a
					_, _ = sim.CalcAmtOut(param)
				}
			}
		})
		b.Run(name+"/multi", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, _ = sim.CalcAmtOuts(param, amounts)
			}
		})
	}
}
