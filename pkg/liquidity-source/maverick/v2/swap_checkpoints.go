package maverickv2

import (
	"maps"
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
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
	tokenAIn  bool
	tickLimit int32
	marks     []swapCheckpoint
	ended     bool // the loop ran out of ticks or input, or failed: no mark after the last
}

type swapCheckpoint struct {
	tick                 int32
	changed              map[int32]Tick // the ticks rewritten so far; never written once a mark holds it
	inBin, inErc, outErc *uint256.Int
	crossed              uint32
	safeFrom             uint256.Int
}

// checkpointSpare is the input the walk's loop runs with: more than any scaled amount it serves, small enough
// that a step's products stay within 256 bits.
var checkpointSpare = new(uint256.Int).Lsh(big256.U1, 190)

var _ = pool.RegisterLegacyAmtOutQuoter(func(p *PoolSimulator, _, _ string) pool.IAmtOutQuoter {
	return &SwapCheckpoints{p: p}
})

// CalcAmtOut is the adapter's CalcAmtOut: CalcAmountOut's result, in uint256.
func (q *SwapCheckpoints) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	tokenInIndex, tokenOutIndex := q.p.GetTokenIndex(tokenIn), q.p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return q.p.legacyCalcAmtOut(param)
	}
	amountIn := param.TokenAmountIn.Amount
	amountOut, gas, swapInfo, err := q.p.calcAmountOut(&amountIn, tokenInIndex, tokenOutIndex, q.swapOut)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut}, Gas: gas,
		SwapInfo: swapInfo}, nil
}

// legacyCalcAmtOut is the adapter's CalcAmtOut for a quote the walk does not serve.
func (p *PoolSimulator) legacyCalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return pool.AsIPoolSim(p).CalcAmtOut(param)
}

// swapOut is swapOut going on from the walk's last mark that scaledIn passes.
func (q *SwapCheckpoints) swapOut(state *MaverickPoolState, scaledIn *uint256.Int, tokenAIn bool) (*uint256.Int, uint32,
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
		l = &swapWalk{tokenAIn: tokenAIn, tickLimit: swapTickLimit(state.ActiveTick, tokenAIn),
			marks: []swapCheckpoint{{tick: state.ActiveTick, inBin: big256.U0, inErc: big256.U0, outErc: big256.U0}}}
		q.walks[side] = l
	}
	for !l.ended && !scaledIn.Lt(&l.marks[len(l.marks)-1].safeFrom) {
		l.extend(state)
	}
	k := sort.Search(len(l.marks), func(i int) bool { return scaledIn.Lt(&l.marks[i].safeFrom) }) - 1
	m := &l.marks[k]
	state.ActiveTick, state.changedTicks = m.tick, maps.Clone(m.changed)
	delta := &Delta{DeltaInBinInternal: m.inBin, DeltaInErc: m.inErc, DeltaOutErc: m.outErc,
		Excess: new(uint256.Int).Sub(scaledIn, m.inErc), TokenAIn: tokenAIn}
	return swapFrom(state, delta, l.tickLimit, m.crossed)
}

// extend runs one more step of the loop from the last mark with the spare input, on a copy of base (the pool's
// state), and keeps a mark after it when it took its tick whole.
func (l *swapWalk) extend(base *MaverickPoolState) {
	m := &l.marks[len(l.marks)-1]
	state := *base
	state.ActiveTick, state.changedTicks = m.tick, maps.Clone(m.changed)
	var rest uint256.Int
	rest.Sub(checkpointSpare, m.inErc)
	delta := &Delta{DeltaInBinInternal: m.inBin, DeltaInErc: m.inErc, DeltaOutErc: m.outErc, Excess: &rest,
		TokenAIn: l.tokenAIn}
	step, crossedBin, err := swapTick(&state, delta, l.tickLimit)
	if err != nil || step.Excess.IsZero() || step.binIn == nil {
		l.ended = true // an amount that gets here fails, or ends in this tick, as the loop does
		return
	}
	crossed := m.crossed
	if crossedBin {
		crossed++
	}
	combine(delta, step)
	// The step takes its tick whole, and leaves input, for an input r left at it with
	// mulDown(r, 1-fee) >= binIn and r > the step's input.
	var need uint256.Int
	fee := l.feeIn(&state)
	if f := new(uint256.Int).Sub(big256.BONE, fee); !f.IsZero() {
		need = *mulDivUp(step.binIn, big256.BONE, f)
	}
	if !need.Gt(step.DeltaInErc) {
		need.AddUint64(step.DeltaInErc, 1)
	}
	next := swapCheckpoint{tick: state.ActiveTick, changed: state.changedTicks, inBin: delta.DeltaInBinInternal,
		inErc: delta.DeltaInErc, outErc: delta.DeltaOutErc, crossed: crossed}
	next.safeFrom.Add(m.inErc, &need)
	if next.safeFrom.Lt(&m.safeFrom) {
		next.safeFrom = m.safeFrom
	}
	l.marks = append(l.marks, next)
}

func (l *swapWalk) feeIn(state *MaverickPoolState) *uint256.Int {
	if l.tokenAIn {
		return uint256.NewInt(state.FeeAIn)
	}
	return uint256.NewInt(state.FeeBIn)
}
