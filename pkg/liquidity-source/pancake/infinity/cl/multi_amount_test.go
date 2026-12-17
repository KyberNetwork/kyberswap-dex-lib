package cl

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// multiGrid is 0 twice, then 1 × 1.25^k up to 1e40, then 2^255 and 2^256-1.
func multiGrid() []uint256.Int {
	out := []uint256.Int{{}, {}}
	for x := 1.0; x < 1e40; x *= 1.25 {
		a, _ := new(big.Float).SetFloat64(math.Floor(x)).Int(nil)
		u := *uint256.MustFromBig(a)
		if u.Gt(&out[len(out)-1]) {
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

func resultString(r *pool.CalcAmtOutResult) string {
	s := fmt.Sprintf("out %s rest %s gas %d", amountString(r.TokenAmountOut),
		amountString(r.RemainingTokenAmountIn), r.Gas)
	si, ok := r.SwapInfo.(SwapInfo)
	if !ok {
		return s + fmt.Sprintf(" info %T", r.SwapInfo)
	}
	return s + fmt.Sprintf(" info rest %v price %v liq %s tick %d hook %v few %v/%d", si.RemainingAmountIn,
		si.NextStateSqrtRatioX96, si.NextStateLiquidity.Dec(), si.NextStateTickCurrent, si.HookSwapInfo,
		si.FewReserve, si.FewIdx)
}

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

func bothWays(t *testing.T, sim *PoolSimulator, what string) {
	t.Helper()
	tokens := sim.GetTokens()
	for _, d := range [][2]string{{tokens[0], tokens[1]}, {tokens[1], tokens[0]}} {
		require.Positive(t, checkMulti(t, sim, d[0], d[1], multiGrid(), what), what)
	}
}

func TestCalcAmtOutsMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	base := samplePool(t, valueobject.ChainIDBSC, [2]bool{true, false})
	_, isBase := base.hook.(*BaseHook)
	require.True(t, isBase, "a hookless pool carries the base hook")
	bothWays(t, base, "base hook")
	bothWays(t, samplePool(t, valueobject.ChainIDArc, [2]bool{true, false}), "arc native in 0")
	bothWays(t, samplePool(t, valueobject.ChainIDArc, [2]bool{false, true}), "arc native in 1")

	noHook := samplePool(t, valueobject.ChainIDBSC, [2]bool{})
	noHook.hook = nil
	bothWays(t, noHook, "no hook")
}

// A walked output above int128 is rejected as CalcAmtOut rejects it.
func TestCalcAmtOutsInt128(t *testing.T) {
	t.Parallel()
	sim := newInt128Pool(t)
	amounts := []uint256.Int{*uint256.MustFromDecimal("1000000000000000000"),
		*uint256.MustFromDecimal("100000000000000000000"), *uint256.MustFromDecimal("10000000000000000000000000"),
		*uint256.MustFromDecimal("100000000000000000000000000")}
	tokens := sim.GetTokens()
	require.Positive(t, checkMulti(t, sim, tokens[1], tokens[0], amounts, "int128"))
	quotes, err := sim.CalcAmtOuts(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokens[1]},
		TokenOut: tokens[0]}, amounts)
	require.NoError(t, err)
	require.ErrorIs(t, quotes[2].Err, ErrAmountExceedsInt128)
}

// A zero input is CalcAmtOut's: the base hook path answers it without the v3 math, the hookless one with it.
func TestCalcAmtOutsZeroInputs(t *testing.T) {
	t.Parallel()
	for _, nilHook := range []bool{false, true} {
		sim := samplePool(t, valueobject.ChainIDBSC, [2]bool{})
		if nilHook {
			sim.hook = nil
		}
		tokens := sim.GetTokens()
		zeros := []uint256.Int{{}, {}, *uint256.NewInt(1e18)}
		checkMulti(t, sim, tokens[0], tokens[1], zeros, fmt.Sprint("zeros, nil hook ", nilHook))
		checkMulti(t, sim, tokens[0], tokens[1], zeros[:2], fmt.Sprint("only zeros, nil hook ", nilHook))
	}
}

// countingHook is the base hook with a fee of its own in beforeSwap, counting its calls.
type countingHook struct {
	*BaseHook
	calls int
}

func (h *countingHook) BeforeSwap(p *BeforeSwapParams) (*BeforeSwapResult, error) {
	h.calls++
	r, err := h.BaseHook.BeforeSwap(p)
	if err == nil {
		r.SwapFee = 7000
	}
	return r, err
}

// A hook other than the base one, even one embedding it, and a token the pool does not hold are CalcAmtOut's.
func TestCalcAmtOutsFallsBack(t *testing.T) {
	t.Parallel()
	sim := samplePool(t, valueobject.ChainIDBSC, [2]bool{})
	h := &countingHook{BaseHook: sim.hook.(*BaseHook)}
	sim.hook = h
	tokens := sim.GetTokens()
	amounts := multiGrid()
	checkMulti(t, sim, tokens[0], tokens[1], amounts, "embedding hook")
	require.Equal(t, 2*len(amounts), h.calls)

	plain := samplePool(t, valueobject.ChainIDBSC, [2]bool{})
	checkMulti(t, plain, "0x00000000000000000000000000000000000000ff", tokens[1], amounts, "foreign")
	checkMulti(t, plain, tokens[1], tokens[1], amounts, "same token")
}

func TestCalcAmtOutsInvalidAmounts(t *testing.T) {
	t.Parallel()
	sim := samplePool(t, valueobject.ChainIDBSC, [2]bool{})
	param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: sim.GetTokens()[0]},
		TokenOut: sim.GetTokens()[1]}
	quotes, err := sim.CalcAmtOuts(param, []uint256.Int{*uint256.NewInt(2), *uint256.NewInt(1)})
	require.ErrorIs(t, err, pool.ErrInvalidAmountsIn)
	require.Nil(t, quotes)
}

// On Arc a native input is scaled up by 1e12 before the v3 math: an input whose scale passes 2^256 is ErrOverflow,
// and so is every larger one; leading zeros stay CalcAmtOut's.
func TestCalcAmtOutsArcScaleOverflow(t *testing.T) {
	t.Parallel()
	sim := samplePool(t, valueobject.ChainIDArc, [2]bool{true, false})
	tokens := sim.GetTokens()
	var edge, past uint256.Int
	edge.SetAllOne()
	edge.Div(&edge, uint256.NewInt(1e12)) // the largest input that scales without overflow
	past.AddUint64(&edge, 1)
	amounts := []uint256.Int{{}, *uint256.NewInt(1e6), edge, past, past, *new(uint256.Int).SetAllOne()}
	require.Positive(t, checkMulti(t, sim, tokens[0], tokens[1], amounts, "arc overflow"))
	quotes, err := sim.CalcAmtOuts(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokens[0]},
		TokenOut: tokens[1]}, amounts)
	require.NoError(t, err)
	for _, q := range quotes[3:] {
		require.ErrorIs(t, q.Err, uniswapv3.ErrOverflow)
	}
}

// pool.CalcAmtOuts uses the cl simulator's own CalcAmtOuts, not the embedded v3 simulator's.
func TestCalcAmtOutsOwnNotEmbedded(t *testing.T) {
	t.Parallel()
	sim := samplePool(t, valueobject.ChainIDArc, [2]bool{true, false})
	require.Equal(t, pool.IPoolSim(sim), sim.MultiAmtOutSimulator())
	require.NotEqual(t, pool.IPoolSim(sim), sim.PoolSimulator.MultiAmtOutSimulator())
	tokens := sim.GetTokens()
	amounts := multiGrid()[100:200]
	quotes, err := pool.CalcAmtOuts(context.Background(), sim, tokens[0], tokens[1], nil, amounts)
	require.NoError(t, err)
	for i, a := range amounts {
		want, werr := sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: tokens[0], Amount: a}, TokenOut: tokens[1]})
		require.Equal(t, werr == nil, quotes[i].Err == nil)
		if werr == nil {
			require.Equal(t, resultString(want), resultString(quotes[i].Result))
		}
	}
}
