package efficientprop

import (
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
)

// asks are the sizes of both directions asked for their quote, their plan and their steps, in that order.
type asks [3][2][]*big.Int

// asksOf asks points' quotes, and the front's plan and the pool's steps of each where plan and steps are set.
func asksOf(points [2][]*big.Int, plan *planRead, steps *stepRead) (a asks) {
	a[0] = points
	if plan != nil {
		a[1] = points
	}
	if steps != nil {
		a[2] = points
	}
	return a
}

func (a asks) calls(door common.Address, tokens [2]common.Address, plan *planRead, steps *stepRead) []call {
	return slices.Concat(quoteCalls(door, tokens, a[0]), plan.calls(door, tokens, a[1]), steps.calls(tokens, a[2]))
}

// split is rets, the answers of a's calls, by what they were asked for.
func (a asks) split(rets [][]byte) (parts [3][][]byte) {
	for k, sizes := range a {
		n := len(sizes[0]) + len(sizes[1])
		parts[k], rets = rets[:n], rets[n:]
	}
	return parts
}

// pick is, of rets, the answers of a's calls, those of want's; not ok where a doesn't ask one of them. Each direction's
// sizes are ascending and distinct.
func (a asks) pick(rets [][]byte, want asks) (out [][]byte, ok bool) {
	for k, sizes := range a {
		for dir := range 2 {
			for _, size := range want[k][dir] {
				i, found := slices.BinarySearchFunc(sizes[dir], size, (*big.Int).Cmp)
				if !found || i >= len(rets) {
					return nil, false
				}
				out = append(out, rets[i])
			}
			rets = rets[min(len(rets), len(sizes[dir])):]
		}
	}
	return out, true
}

// within is whether a and b are less than b/2^n apart.
func within(a, b *big.Int, n uint) bool {
	d := new(big.Int).Sub(a, b)
	return d.Abs(d).Cmp(new(big.Int).Rsh(b, n)) <= 0
}
