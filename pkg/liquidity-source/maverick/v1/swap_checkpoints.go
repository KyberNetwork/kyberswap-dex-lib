package maverickv1

import (
	"maps"
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// SwapCheckpoints quotes amounts of one pool state as the pool's IPoolSim adapter does. A swap takes every tick before
// the one it ends in whole, and what a whole tick takes and gives does not depend on the amount, so the quoter
// runs the swap loop once per direction with input to spare, keeping the loop's state after each whole tick, and a
// quote goes on from the last of these that its amount passes.
type SwapCheckpoints struct {
	p     *PoolSimulator
	walks [2]*swapWalk // by tokenAIn
}

// swapWalk is a direction's walk: marks[k] is the loop's state after k whole ticks, which every amount of at
// least its safeFrom passes with input left. Every amount reaches marks[0], the pool's own state.
type swapWalk struct {
	tokenAIn bool
	marks    []swapCheckpoint
	ended    bool // the loop ran out of ticks or input, failed, or reached its iteration cap: no mark after the last
}

type swapCheckpoint struct {
	tick                 int32
	changed              map[uint32]Bin // the bins rewritten so far; never written once a mark holds it
	inBin, inErc, outErc uint256.Int
	decrementTick        bool
	ticksSwapped         int
	safeFrom             uint256.Int
}

// checkpointSpare is the input the walk's loop runs with: more than any scaled amount it serves, small enough
// that a step's products stay within 256 bits.
var checkpointSpare = new(uint256.Int).Lsh(uint256.NewInt(1), 190)

var _ = pool.RegisterLegacyAmtOutQuoter(func(p *PoolSimulator, _, _ string) pool.IAmtOutQuoter {
	return &SwapCheckpoints{p: p}
})

// CalcAmtOut is the adapter's CalcAmtOut: CalcAmountOut's result, in uint256.
func (q *SwapCheckpoints) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	tokenInIndex, tokenOutIndex := q.p.GetTokenIndex(tokenIn), q.p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return pool.AsIPoolSim(q.p).CalcAmtOut(param)
	}
	amountIn := param.TokenAmountIn.Amount
	amountOut, gas, swapInfo, err := q.p.calcAmountOut(&amountIn, tokenInIndex, tokenOutIndex, q.swapOut)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut}, Gas: gas,
		SwapInfo: swapInfo}, nil
}

// swapOut is swapOut going on from the walk's last mark that scaledIn passes.
func (q *SwapCheckpoints) swapOut(state *MaverickPoolState, scaledIn *uint256.Int, tokenAIn bool) (*uint256.Int, int,
	error) {
	if !scaledIn.Lt(checkpointSpare) {
		return swapOut(state, scaledIn, tokenAIn)
	}
	side := 0
	if tokenAIn {
		side = 1
	}
	l := q.walks[side]
	if l == nil {
		l = &swapWalk{tokenAIn: tokenAIn, marks: []swapCheckpoint{{tick: state.ActiveTick}}}
		q.walks[side] = l
	}
	for !l.ended && !scaledIn.Lt(&l.marks[len(l.marks)-1].safeFrom) {
		l.extend(state)
	}
	k := sort.Search(len(l.marks), func(i int) bool { return scaledIn.Lt(&l.marks[i].safeFrom) }) - 1
	m := &l.marks[k]
	delta := m.delta(tokenAIn)
	delta.Excess.Sub(scaledIn, &m.inErc)
	state.ActiveTick, state.changedBins = m.tick, maps.Clone(m.changed)
	_, amountOut, ticksSwapped, err := swapFrom(state, delta, m.ticksSwapped, false)
	return amountOut, ticksSwapped, err
}

// delta is the loop's delta at m, as swap makes it, with no excess.
func (m *swapCheckpoint) delta(tokenAIn bool) *Delta {
	return &Delta{
		DeltaInBinInternal: new(uint256.Int).Set(&m.inBin),
		DeltaInErc:         new(uint256.Int).Set(&m.inErc),
		DeltaOutErc:        new(uint256.Int).Set(&m.outErc),
		Excess:             new(uint256.Int),
		SqrtPriceLimit:     new(uint256.Int),
		SqrtLowerTickPrice: new(uint256.Int),
		SqrtUpperTickPrice: new(uint256.Int),
		SqrtPrice:          new(uint256.Int),
		TokenAIn:           tokenAIn,
		DecrementTick:      m.decrementTick,
	}
}

// extend runs one more step of the loop from the last mark with the spare input, on a copy of base (the pool's
// state), and keeps a mark after it when it took its tick whole.
func (l *swapWalk) extend(base *MaverickPoolState) {
	m := &l.marks[len(l.marks)-1]
	if m.ticksSwapped >= MaxSwapCalcIter { // the next step is the loop's last: it caps every amount that gets there
		l.ended = true
		return
	}
	state := *base
	state.ActiveTick, state.changedBins = m.tick, maps.Clone(m.changed)
	delta := m.delta(l.tokenAIn)
	delta.Excess.Sub(checkpointSpare, &m.inErc)
	step, err := swapTick(delta, &state)
	if err != nil || step.Excess.IsZero() || step.binIn == nil || step.SwappedToMaxPrice {
		l.ended = true // an amount that gets here fails, or ends in this tick, as the loop does
		return
	}
	// The step takes its tick whole, and leaves input, for an input r left at it with mul(r, 1-fee) >= binIn and
	// r > the step's input.
	need, ok := l.leastWhole(base.Fee, step.binIn)
	if !ok {
		l.ended = true
		return
	}
	if !need.Gt(step.DeltaInErc) {
		need.AddUint64(step.DeltaInErc, 1)
	}
	combine(delta, step)
	next := swapCheckpoint{tick: state.ActiveTick, changed: state.changedBins, inBin: *delta.DeltaInBinInternal,
		inErc: *delta.DeltaInErc, outErc: *delta.DeltaOutErc, decrementTick: delta.DecrementTick,
		ticksSwapped: m.ticksSwapped + 1}
	next.safeFrom.Add(&m.inErc, &need)
	if next.safeFrom.Lt(&m.safeFrom) {
		next.safeFrom = m.safeFrom
	}
	l.marks = append(l.marks, next)
}

// leastWhole is the least r below the spare input with mul(r, 1-fee) >= binIn; ok is false when there is none.
// mul(r, f) is r*f/1e18 rounded half up (above 0.499999999999999999), which is at least binIn exactly when
// r*f >= binIn*1e18 - 1e18 + 499999999999999999 + 1; the steps around that bound check it against mul itself.
func (l *swapWalk) leastWhole(fee, binIn *uint256.Int) (uint256.Int, bool) {
	var f, r uint256.Int
	f.Sub(Bone, fee)
	reaches := func(r *uint256.Int) bool {
		v, err := mul(r, &f)
		return err == nil && !v.Lt(binIn)
	}
	if binIn.IsZero() {
		return r, true
	}
	if f.IsZero() {
		return r, false
	}
	var p uint256.Int
	p.Mul(binIn, Bone)
	p.Sub(&p, Bone)
	p.Add(&p, MulConst49_17)
	p.AddUint64(&p, 1)
	r.Add(&p, &f)
	r.SubUint64(&r, 1)
	r.Div(&r, &f) // ceil(p / f)
	for i := 0; i < 4 && !r.IsZero() && reaches(new(uint256.Int).SubUint64(&r, 1)); i++ {
		r.SubUint64(&r, 1)
	}
	for i := 0; i < 4 && !reaches(&r); i++ {
		r.AddUint64(&r, 1)
	}
	if !reaches(&r) || !r.Lt(checkpointSpare) || (!r.IsZero() && reaches(new(uint256.Int).SubUint64(&r, 1))) {
		return r, false
	}
	return r, true
}
