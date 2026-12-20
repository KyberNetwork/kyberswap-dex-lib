package limitorder

import (
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// SwapCheckpoints quotes amounts of one pool state as CalcAmtOut does. A fill uses up its orders in turn, and
// what it does with an order it uses up depends on the order, the limit and the orders before it, not on
// the amount. So the quoter fills the side's orders once with an amount no order can take all of,
// marking where the fill stands after each order, and a quote resumes CalcAmtOut's own fill from the
// last mark its amount is sure to reach. A quote's result is CalcAmtOut's, unit for unit: each mark keeps
// the least amount that uses up every order before it as the walk did, and the limit's balances that the
// walk read up to it, which a quote checks against its own limit before resuming.
type SwapCheckpoints struct {
	p *PoolSimulator

	// walked: the walk was made for side, with a limit (hasLimit) whose allowed senders were senders,
	// over orderIDs, the side's orders those senders may fill.
	walked, hasLimit bool
	side             SwapSide
	senders          string
	orderIDs         []int64

	marks    []swapCheckpoint
	infos    []*FilledOrderInfo // the fill's orders up to the last mark
	used     []usedMaking       // what the fill set aside of each maker's balance, in order
	reads    []limitRead        // the limit's balances the walk read, each key once, in order
	balances []makerBalance     // the makers' balances the fill's orders show, in order
}

// swapCheckpoint is where the walk's fill stands after orderIDs[index].
type swapCheckpoint struct {
	index int
	// need is the least amountIn whose fill uses up every order up to index as the walk's did.
	need uint256.Int
	// spent is what those orders took of amountIn.
	spent                                             uint256.Int
	totalAmountOut, totalFeeAmount, totalMakingAmount uint256.Int
	infos, used, reads, balances                      int // how many of the quoter's lists it has
}

type usedMaking struct {
	maker  string
	making uint256.Int
}

type limitRead struct {
	key   string
	ok    bool // the limit has a balance for key
	value uint256.Int
}

type makerBalance struct {
	maker, balance string
}

// maxSwapCheckpoints bounds the walk; a quote past its last mark resumes from there.
const maxSwapCheckpoints = 1 << 12

var _ = pool.RegisterLegacyAmtOutQuoter(func(p *PoolSimulator, _, _ string) pool.IAmtOutQuoter {
	return &SwapCheckpoints{p: p}
})

func (q *SwapCheckpoints) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	p := q.p
	tokenOut, limit := params.TokenOut, params.Limit
	side := p.getSwapSide(params.TokenAmountIn.Token, tokenOut)
	senders := ""
	if limit != nil {
		senders = limit.GetAllowedSenders()
	}
	if !q.walked || q.side != side || q.hasLimit != (limit != nil) || q.senders != senders {
		q.walk(side, limit, senders)
	}
	amountIn := params.TokenAmountIn.Amount
	k := sort.Search(len(q.marks), func(i int) bool { return q.marks[i].need.Gt(&amountIn) }) - 1
	for ; k >= 0 && !q.sameReads(limit, q.marks[k].reads); k-- {
	}
	if k < 0 {
		return p.CalcAmtOut(params)
	}
	m := &q.marks[k]

	st := fillState{
		swapInfo: SwapInfo{
			FilledOrders: make([]*FilledOrderInfo, m.infos, m.infos+4),
			SwapSide:     side,
			AmountIn:     amountIn.Dec(),
		},
		balances:          makerBalances{limit: limit},
		totalAmountOut:    m.totalAmountOut,
		totalFeeAmount:    m.totalFeeAmount,
		totalMakingAmount: m.totalMakingAmount,
	}
	st.amountIn.Sub(&amountIn, &m.spent)
	usedByMaker := make(map[string]uint256.Int, len(p.allMakersBalanceAllowance))
	copies := make([]FilledOrderInfo, m.infos)
	for i, info := range q.infos[:m.infos] {
		copies[i] = *info
		st.swapInfo.FilledOrders[i] = &copies[i]
	}
	for _, u := range q.used[:m.used] {
		addUsedMaking(usedByMaker, u.maker, &u.making)
	}
	if m.balances > 0 {
		st.balances.byMaker = make(map[string]string, max(m.balances, 4))
		for _, b := range q.balances[:m.balances] {
			st.balances.byMaker[b.maker] = b.balance
		}
	}
	amountOut, _, swapInfo, _, err := p.fillFrom(&st, usedByMaker, q.orderIDs, m.index+1, limit)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: amountOut},
		Gas:            p.estimateGas(len(swapInfo.FilledOrders)),
		SwapInfo:       swapInfo,
	}, nil
}

// sameReads reports whether limit has the balances the walk read, up to the first n.
func (q *SwapCheckpoints) sameReads(limit pool.SwapLimit, n int) bool {
	for _, r := range q.reads[:n] {
		v := limit.GetLimit(r.key)
		if (v != nil) != r.ok || v != nil && !v.Eq(&r.value) {
			return false
		}
	}
	return true
}

// walk fills the side's orders that senders may fill, with limit, from an amount none of them can take
// all of, and marks the fill after each order it uses up or skips whatever the amount.
func (q *SwapCheckpoints) walk(side SwapSide, limit pool.SwapLimit, senders string) {
	p := q.p
	q.walked, q.side, q.hasLimit, q.senders = true, side, limit != nil, senders
	q.marks, q.infos, q.used, q.reads, q.balances = q.marks[:0], nil, q.used[:0], q.reads[:0], q.balances[:0]
	q.orderIDs = p.getOrderIDsBySwapSide(side)
	if limit != nil {
		q.orderIDs = p.filterOrdersByAllowedSenders(q.orderIDs, senders)
	}

	var rec pool.SwapLimit
	if limit != nil {
		rec = &readRecorder{SwapLimit: limit, q: q, seen: map[string]bool{}}
	}
	st := fillState{
		swapInfo: SwapInfo{FilledOrders: []*FilledOrderInfo{}},
		balances: makerBalances{limit: rec},
	}
	usedByMaker := make(map[string]uint256.Int, len(p.allMakersBalanceAllowance))
	shown := map[string]bool{}
	var start, need, spent, x uint256.Int
	start.SetAllOne()
	st.amountIn.Set(&start)
	defer func() { _ = recover() }() // a panic ends the walk; quotes past it take CalcAmtOut's path

	for i := range q.orderIDs {
		if len(q.marks) == maxSwapCheckpoints {
			return
		}
		spent.Sub(&start, &st.amountIn) // what the orders before i took
		step, err := p.fillOne(&st, usedByMaker, q.orderIDs, i, rec)
		if err != nil {
			return
		}
		switch step {
		case stepNoRemaining: // skipped whatever the amount
		case stepUsedUp:
			// a fill uses up order i as the walk did when what it has left after the orders before i
			// still buys more than the order's remaining taking: amountIn >= spent + x
			if !minAmountAbove(&x, &st.terms, &st.remainingTaking) {
				return
			}
			if _, overflow := x.AddOverflow(&x, &spent); overflow {
				return
			}
			if x.Gt(&need) {
				need.Set(&x)
			}
			order := p.ordersMapping[q.orderIDs[i]]
			q.used = append(q.used, usedMaking{maker: order.Maker, making: st.remainingMaking})
			if limit != nil && !shown[order.Maker] {
				shown[order.Maker] = true
				q.balances = append(q.balances, makerBalance{maker: order.Maker, balance: st.balances.byMaker[order.Maker]})
			}
		default: // what the fill does with the order depends on the amount
			return
		}
		q.infos = st.swapInfo.FilledOrders
		m := swapCheckpoint{index: i, need: need, totalAmountOut: st.totalAmountOut, totalFeeAmount: st.totalFeeAmount,
			totalMakingAmount: st.totalMakingAmount, infos: len(q.infos), used: len(q.used), reads: len(q.reads),
			balances: len(q.balances)}
		m.spent.Sub(&start, &st.amountIn)
		q.marks = append(q.marks, m)
	}
}

// minAmountAbove sets x to the least amountIn whose amountAfterTakerFee under t is above taking, and
// reports whether it fits in 256 bits.
func minAmountAbove(x *uint256.Int, t *orderTerms, taking *uint256.Int) bool {
	var target uint256.Int
	if _, overflow := target.AddOverflow(taking, uint256.NewInt(1)); overflow {
		return false
	}
	if !t.takerAssetFee || t.feePct.IsZero() {
		x.Set(&target)
		return true
	}
	// amountAfterTakerFee(x) = floor(x * BPS / (BPS + feePct)) >= target from x = ceil(target * (BPS + feePct) / BPS)
	var denominator, after, prev, rem uint256.Int
	denominator.Add(big256.UBasisPoint, &t.feePct)
	if _, overflow := x.MulDivOverflow(&target, &denominator, big256.UBasisPoint); overflow {
		return false
	}
	rem.MulMod(&target, &denominator, big256.UBasisPoint)
	if !rem.IsZero() {
		if _, overflow := x.AddOverflow(x, uint256.NewInt(1)); overflow {
			return false
		}
	}
	// check it is the least: amountAfterTakerFee is non-decreasing in amountIn
	for t.amountAfterTakerFee(&after, x).Lt(&target) {
		if _, overflow := x.AddOverflow(x, uint256.NewInt(1)); overflow {
			return false
		}
	}
	for !x.IsZero() {
		prev.SubUint64(x, 1)
		if t.amountAfterTakerFee(&after, &prev).Lt(&target) {
			break
		}
		x.Set(&prev)
	}
	return true
}

// readRecorder is the walk's limit: it records each balance read, each key once.
type readRecorder struct {
	pool.SwapLimit
	q    *SwapCheckpoints
	seen map[string]bool
}

func (r *readRecorder) GetLimit(key string) *uint256.Int {
	v := r.SwapLimit.GetLimit(key)
	if !r.seen[key] {
		r.seen[key] = true
		read := limitRead{key: key, ok: v != nil}
		if v != nil {
			read.value.Set(v)
		}
		r.q.reads = append(r.q.reads, read)
	}
	return v
}
