package bin

import (
	"slices"
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// maxSwapCheckpoints bounds the bins an amount-out quoter walks ahead of its quotes.
const maxSwapCheckpoints = 1 << 12

// SwapCheckpoints quotes amounts of one pool state in one direction as CalcAmtOut does, walking the bins once
// instead of once per amount. A swap takes all of each bin it passes but the last, and what it takes of a
// bin it takes all of depends on the bin alone. So the walk marks where a swap stands after each bin it
// takes all of, and a quote resumes CalcAmtOut's walk from the last mark its amount reaches, with what
// that mark took. A quote's result is CalcAmtOut's, unit for unit; its reserve changes for the bins
// before that mark are shared by the quotes that pass them.
type SwapCheckpoints struct {
	p                    *PoolSimulator
	swapForY             bool
	walked               bool
	protocolFee, swapFee *uint256.Int
	marks                []swapCheckpoint // after the bins a swap takes all of, by amount taken
}

// swapCheckpoint is where a swap stands once it has taken all of the bin id and those before it: taken is the
// amount in that took them.
type swapCheckpoint struct {
	id                 uint32
	taken              uint256.Int
	amountsUnspecified uint256.Int
	pFee               *uint256.Int
	binsReserveChanges []binReserveChanges
}

var _ = pool.RegisterAmtOutQuoter(func(p *PoolSimulator, _, _ string) pool.IAmtOutQuoter {
	return &SwapCheckpoints{p: p}
})

func (q *SwapCheckpoints) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return q.p.calcAmtOut(params, q.swap)
}

// swap is the pool's exact-in swap, resumed from the last mark that amountIn takes all the bins of.
func (q *SwapCheckpoints) swap(swapForY bool, amountIn *uint256.Int) (*swapResult, error) {
	p := q.p
	protocolFee, swapFee, err := p.swapStart(true, swapForY, amountIn)
	if err != nil {
		return nil, err
	}
	if !q.walked {
		q.walk(swapForY, protocolFee, swapFee)
	} else if swapForY != q.swapForY {
		return p.swapFrom(true, swapForY, protocolFee, swapFee, &swapState{id: p.activeId, amountsLeft: amountIn}, false)
	}
	// The last mark whose bins this amount takes all of.
	k := sort.Search(len(q.marks), func(i int) bool { return q.marks[i].taken.Gt(amountIn) }) - 1
	if k < 0 {
		return p.swapFrom(true, swapForY, protocolFee, swapFee, &swapState{id: p.activeId, amountsLeft: amountIn}, false)
	}
	m := &q.marks[k]
	st := &swapState{
		id:                 m.id,
		amountsLeft:        amountIn.Sub(amountIn, &m.taken),
		amountsUnspecified: m.amountsUnspecified,
		pFee:               m.pFee,
		binsReserveChanges: slices.Clip(m.binsReserveChanges),
	}
	return p.swapFrom(true, swapForY, protocolFee, swapFee, st, true)
}

// walk swaps as much as there is through the bins, marking where the swap stands after each bin it takes
// all of, until a bin fails or the bins run out.
func (q *SwapCheckpoints) walk(swapForY bool, protocolFee, swapFee *uint256.Int) {
	q.walked, q.swapForY = true, swapForY
	p := q.p
	var maxIn uint256.Int
	maxIn.SetAllOne()
	st := &swapState{id: p.activeId, amountsLeft: new(uint256.Int).Set(&maxIn)}
	defer func() { _ = recover() }() // a bin that panics ends the marks; quotes past it panic as CalcAmtOut does
	for len(q.marks) < maxSwapCheckpoints {
		bin, err := GetBinById(p.bins, st.id)
		if err != nil {
			return
		}
		if !bin.IsEmpty(!swapForY) {
			if err = p.swapBin(true, swapForY, protocolFee, swapFee, &bin, st); err != nil {
				return
			}
			m := swapCheckpoint{
				id:                 st.id,
				amountsUnspecified: st.amountsUnspecified,
				pFee:               st.pFee,
				binsReserveChanges: slices.Clip(st.binsReserveChanges),
			}
			m.taken.Sub(&maxIn, st.amountsLeft)
			q.marks = append(q.marks, m)
		}
		if st.id, err = GetNextNonEmptyBin(swapForY, p.bins, st.id); err != nil {
			return
		}
	}
}
