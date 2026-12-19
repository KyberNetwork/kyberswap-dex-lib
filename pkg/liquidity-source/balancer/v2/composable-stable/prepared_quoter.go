package composablestable

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// invariantMemoSize bounds the invariants a memo keeps. Those of the pool's own balances, which every
// quote solves again, are the first ones in; an invariant of balances after a join or exit differs per
// amount and is kept only while there is room.
const invariantMemoSize = 8

// invariantMemo keeps StableMath.CalculateInvariantV2's results by its arguments. The function depends on
// nothing else, so a kept result is the one it would give. A nil memo keeps nothing.
type invariantMemo struct {
	entries []invariantEntry
}

type invariantEntry struct {
	amp      uint256.Int
	balances []uint256.Int
	inv      uint256.Int
	err      error
}

func (m *invariantMemo) calculateInvariant(amp *uint256.Int, balances []*uint256.Int) (*uint256.Int, error) {
	if m == nil || amp == nil {
		return math.StableMath.CalculateInvariantV2(amp, balances)
	}
	for _, b := range balances {
		if b == nil {
			return math.StableMath.CalculateInvariantV2(amp, balances)
		}
	}
next:
	for i := range m.entries {
		e := &m.entries[i]
		if !e.amp.Eq(amp) || len(e.balances) != len(balances) {
			continue
		}
		for j := range balances {
			if !e.balances[j].Eq(balances[j]) {
				continue next
			}
		}
		if e.err != nil {
			return nil, e.err
		}
		return new(uint256.Int).Set(&e.inv), nil // a copy: callers may change what they get
	}
	inv, err := math.StableMath.CalculateInvariantV2(amp, balances)
	if len(m.entries) < invariantMemoSize && (err != nil || inv != nil) {
		e := invariantEntry{amp: *amp, balances: make([]uint256.Int, len(balances)), err: err}
		for j, b := range balances {
			e.balances[j] = *b
		}
		if inv != nil {
			e.inv = *inv
		}
		m.entries = append(m.entries, e)
	}
	return inv, err
}

// PreparedQuoter quotes amounts of one pool state as CalcAmtOut does, with the invariants of the pool's own
// balances solved once instead of once per amount. A quote's result is CalcAmtOut's, unit for unit.
type PreparedQuoter struct {
	p *PoolSimulator // a copy of the pool whose swap simulators keep their invariants in a memo
}

var _ = pool.RegisterAmtOutQuoter((*PoolSimulator).newAmtOutQuoter)

func (s *PoolSimulator) newAmtOutQuoter(_, _ string) pool.IAmtOutQuoter {
	memo := &invariantMemo{}
	p := *s
	if s.regularSimulator != nil {
		r := *s.regularSimulator
		r.memo = memo
		p.regularSimulator = &r
	}
	if s.bptSimulator != nil {
		b := *s.bptSimulator
		b.memo = memo
		p.bptSimulator = &b
	}
	return &PreparedQuoter{p: &p}
}

func (q *PreparedQuoter) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return q.p.CalcAmtOut(param)
}
