package pool

import (
	"reflect"
	"sync"

	"github.com/holiman/uint256"
)

// IAmtOutQuoter quotes one direction of one pool state, as the simulator that made it would: CalcAmtOut's
// result and error for the same params, unit for unit. It may keep work between quotes that depends only on
// the state, so the simulator must not change while it is used. It is not safe for concurrent use.
type IAmtOutQuoter interface {
	CalcAmtOut(params CalcAmtOutParams) (*CalcAmtOutResult, error)
}

// AmtOutValue is what a sampler reads of a CalcAmtOut result: the output amount (HasOut: the result has a
// TokenAmountOut), the input left over (HasRemaining: the result has a RemainingTokenAmountIn) and the gas.
type AmtOutValue struct {
	AmountOut, RemainingIn uint256.Int
	HasOut, HasRemaining   bool
	Gas                    int64
}

// IsValid is the result's IsValid: an output that is not zero.
func (v *AmtOutValue) IsValid() bool { return v.HasOut && !v.AmountOut.IsZero() }

// AmtOutValueOf is res's value (the zero value for a nil res).
func AmtOutValueOf(res *CalcAmtOutResult) (v AmtOutValue) {
	if res == nil {
		return v
	}
	v.Gas = res.Gas
	if res.TokenAmountOut != nil {
		v.AmountOut, v.HasOut = res.TokenAmountOut.Amount, true
	}
	if res.RemainingTokenAmountIn != nil {
		v.RemainingIn, v.HasRemaining = res.RemainingTokenAmountIn.Amount, true
	}
	return v
}

// IAmtOutValueQuoter is an amount-out quoter that also quotes a value without building a result:
// CalcAmtOutValue(params) is AmtOutValueOf of CalcAmtOut(params), with the same error, for a caller that reads only
// the amounts and the gas of many quotes (a sampler). It saves the result's allocations, not the swap.
type IAmtOutValueQuoter interface {
	IAmtOutQuoter
	CalcAmtOutValue(params CalcAmtOutParams) (AmtOutValue, error)
}

// CalcAmtOutValue is q's value quote of params: CalcAmtOutValue when q has one, else the value of its CalcAmtOut.
func CalcAmtOutValue(q IAmtOutQuoter, params CalcAmtOutParams) (AmtOutValue, error) {
	if vq, ok := q.(IAmtOutValueQuoter); ok {
		return vq.CalcAmtOutValue(params)
	}
	res, err := q.CalcAmtOut(params)
	if err != nil {
		return AmtOutValue{}, err
	}
	return AmtOutValueOf(res), nil
}

// outQuoters are the registered amount-out quoter makers, by the simulator's exact type.
var outQuoters sync.Map

// RegisterAmtOutQuoter registers make as the amount-out quoter maker of simulators of type T exactly: a type that
// embeds T, and may quote differently, gets none of T's.
func RegisterAmtOutQuoter[T IPoolSim](make func(sim T, tokenIn, tokenOut string) IAmtOutQuoter) bool {
	outQuoters.Store(reflect.TypeFor[T](), func(sim any, tokenIn, tokenOut string) IAmtOutQuoter {
		return make(sim.(T), tokenIn, tokenOut)
	})
	return true
}

// RegisterLegacyAmtOutQuoter registers make as the amount-out quoter maker of legacy simulators of type T exactly,
// which NewAmtOutQuoter finds behind their IPoolSim adapter (UnwrapPoolSim). Such an amount-out quoter quotes as the
// adapter's CalcAmtOut does.
func RegisterLegacyAmtOutQuoter[T IPoolSimulator](make func(sim T, tokenIn, tokenOut string) IAmtOutQuoter) bool {
	outQuoters.Store(reflect.TypeFor[T](), func(sim any, tokenIn, tokenOut string) IAmtOutQuoter {
		return make(sim.(T), tokenIn, tokenOut)
	})
	return true
}

// NewAmtOutQuoter is an amount-out quoter of tokenIn to tokenOut on sim's current state, for a caller quoting many
// amounts on that state (a sampler, a search); nil when sim's type has none, or none for the direction.
func NewAmtOutQuoter(sim IPoolSim, tokenIn, tokenOut string) IAmtOutQuoter {
	if sim == nil {
		return nil
	}
	var raw any = sim
	f, ok := outQuoters.Load(reflect.TypeOf(raw))
	if !ok {
		raw = UnwrapPoolSim(sim)
		if t := reflect.TypeOf(raw); t == reflect.TypeOf(sim) {
			return nil
		} else if f, ok = outQuoters.Load(t); !ok {
			return nil
		}
	}
	return f.(func(any, string, string) IAmtOutQuoter)(raw, tokenIn, tokenOut)
}

// CalcAmtOutWithLegacy is the IPoolSim adapter's CalcAmtOut of a legacy simulator, with calc in place of its
// CalcAmountOut: what a legacy simulator's amount-out quoter returns to quote as the adapter does.
func CalcAmtOutWithLegacy(params CalcAmtOutParams,
	calc func(CalcAmountOutParams) (*CalcAmountOutResult, error)) (*CalcAmtOutResult, error) {
	res, err := calc(CalcAmountOutParams{
		TokenAmountIn: tokenAmountFromAmt(&params.TokenAmountIn),
		TokenOut:      params.TokenOut,
		Limit:         AsSwapLimitBig(params.Limit),
	})
	if err != nil || res == nil {
		return nil, err
	}
	return calcAmtOutResultFromBig(res)
}
