package pool

import (
	"reflect"
	"sync"
)

// IOutQuoter quotes one direction of one pool state, as the simulator that made it would: CalcAmtOut's
// result and error for the same params, unit for unit. It may keep work between quotes that depends only on
// the state, so the simulator must not change while it is used. It is not safe for concurrent use.
type IOutQuoter interface {
	CalcAmtOut(params CalcAmtOutParams) (*CalcAmtOutResult, error)
}

// outQuoters are the registered out-quoter makers, by the simulator's exact type.
var outQuoters sync.Map

// RegisterOutQuoter registers make as the out-quoter maker of simulators of type T exactly: a type that
// embeds T, and may quote differently, gets none of T's.
func RegisterOutQuoter[T IPoolSim](make func(sim T, tokenIn, tokenOut string) IOutQuoter) bool {
	outQuoters.Store(reflect.TypeFor[T](), func(sim IPoolSim, tokenIn, tokenOut string) IOutQuoter {
		return make(sim.(T), tokenIn, tokenOut)
	})
	return true
}

// NewOutQuoter is an out-quoter of tokenIn to tokenOut on sim's current state, for a caller quoting many
// amounts on that state (a sampler, a search); nil when sim's type has none, or none for the direction.
func NewOutQuoter(sim IPoolSim, tokenIn, tokenOut string) IOutQuoter {
	if sim == nil {
		return nil
	}
	f, ok := outQuoters.Load(reflect.TypeOf(sim))
	if !ok {
		return nil
	}
	return f.(func(IPoolSim, string, string) IOutQuoter)(sim, tokenIn, tokenOut)
}
