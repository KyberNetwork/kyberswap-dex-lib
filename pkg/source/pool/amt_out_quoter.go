package pool

import (
	"reflect"
	"sync"
)

// IAmtOutQuoter quotes one direction of one pool state, as the simulator that made it would: CalcAmtOut's
// result and error for the same params, unit for unit. It may keep work between quotes that depends only on
// the state, so the simulator must not change while it is used. It is not safe for concurrent use.
type IAmtOutQuoter interface {
	CalcAmtOut(params CalcAmtOutParams) (*CalcAmtOutResult, error)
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
