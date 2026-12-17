package uniswapv3

import (
	"math"

	"github.com/holiman/uint256"
)

// firstRunWords is the room a quoter first makes for a run's words; a run that goes on grows it.
const firstRunWords = 64

// runWord is one empty word of a float run as walkWordsFloat prices it: its input before and after the fee, and its
// output.
type runWord struct{ in, inFee, out float64 }

// floatRun holds the words of the last float run the quoter walked, priced as walkWordsFloat prices them. A run's words
// depend only on where it starts (tick, price and liquidity), not on the input left, which decides only how many of
// them the run walks. So an input that starts the same run reads the words priced so far and prices only the words
// past them; adding them up in walkWordsFloat's order, it walks exactly the words, and gets exactly the sums, that
// walkWordsFloat would.
type floatRun struct {
	tick             int
	price, liquidity uint256.Int
	words            []runWord
	next             edgeF // the price at the end of the last priced word
}

// walkRun is walkWordsFloat for the quoter's exact-input swaps, its words read from the loop's floatRun when the run
// starts where that one did. It returns what walkWordsFloat returns, bit for bit.
func (l *exactInLoop) walkRun(tick, listTick int, liquidity, sqrtPriceX96, amountSpecifiedRemaining,
	amountCalculated *uint256.Int) (int, int, bool, error) {
	p, zeroForOne := l.p, l.zeroForOne
	if !l.haveLimitTick {
		var err error
		if l.limitTick, err = GetTickAtSqrtRatio(&l.limit); err != nil {
			return tick, 0, false, err
		}
		l.haveLimitTick = true
	}
	wordTicks := p.TickSpacing << 8
	var edge, n int
	if zeroForOne {
		edge = tick + 1
		n = (edge - max(listTick, l.limitTick, MinTick-1) - 1) / wordTicks
	} else {
		edge = tick
		n = (min(listTick, l.limitTick, MaxTick+1) - edge - 1) / wordTicks
	}
	if n <= 0 {
		return tick, 0, true, nil
	}

	var upEdges *upEdgeTable
	if !zeroForOne {
		upEdges = upEdgeTableFor(p.TickSpacing)
	}
	if liquidity.IsZero() {
		tick, j, err := p.landOnWordEdge(zeroForOne, edge, n, wordTicks, upEdges, sqrtPriceX96)
		return tick, j, err == nil, err
	}
	run := &l.run
	// A run start's price is never 0, so a new loop's zero run never matches. Along one walk the price alone tells
	// runs apart; the tick and liquidity are kept as a guard.
	if run.tick != tick || !run.price.Eq(sqrtPriceX96) || !run.liquidity.Eq(liquidity) {
		run.tick, run.price, run.liquidity, run.words = tick, *sqrtPriceX96, *liquidity, run.words[:0]
		run.next = splitFloat(sqrtPriceX96)
		if run.words == nil {
			run.words = make([]runWord, 0, min(n, firstRunWords))
		}
	}
	var tmp uint256.Int
	rem := tmp.Abs(amountSpecifiedRemaining).Float64()
	lessFee := float64(maxFeeInt-p.Fee) / maxFeeInt * (1 - floatBias)

	var sumIn, sumOut float64
	var lastIn, lastOut float64
	j := 0
	for ; j < n; j++ {
		if j == len(run.words) {
			if err := l.priceRunWord(run, edge, j, wordTicks, upEdges, liquidity); err != nil {
				return tick, 0, false, err
			}
		}
		w := &run.words[j]
		if rem*lessFee-1 < w.in {
			break
		}
		rem -= w.inFee
		sumIn, sumOut = sumIn+w.inFee, sumOut+w.out
		lastIn, lastOut = w.inFee, w.out
	}
	if j == 0 {
		return tick, 0, false, nil
	}

	var in, out uint256.Int
	setFloat(&in, sumIn)
	setFloat(&out, sumOut)
	// as in walkWordsFloat: one word fewer when the run's float sum overshoots what is left
	if overshoots(true, &in, &out, amountSpecifiedRemaining, &tmp) {
		if j--; j == 0 {
			return tick, 0, false, nil
		}
		setFloat(&in, sumIn-lastIn)
		setFloat(&out, sumOut-lastOut)
		if overshoots(true, &in, &out, amountSpecifiedRemaining, &tmp) {
			return tick, 0, false, nil
		}
	}
	amountSpecifiedRemaining.Sub(amountSpecifiedRemaining, &in)
	amountCalculated.Sub(amountCalculated, &out)

	tick, j, err := p.landOnWordEdge(zeroForOne, edge, j, wordTicks, upEdges, sqrtPriceX96)
	return tick, j, err == nil && j == n, err
}

// priceRunWord prices the run's word j as walkWordsFloat does and appends it to run.words.
func (l *exactInLoop) priceRunWord(run *floatRun, edge, j, wordTicks int, upEdges *upEdgeTable,
	liquidity *uint256.Int) error {
	p, zeroForOne := l.p, l.zeroForOne
	l.runWordsPriced++
	var next edgeF
	if zeroForOne {
		next = downEdgeFloats[(edge-(j+1)*wordTicks)>>8-minDownEdge]
	} else if e := edge + (j+1)*wordTicks; upEdges != nil {
		next = upEdges.floats[(e/p.TickSpacing)>>8-upEdges.minWord]
	} else {
		var tmp uint256.Int
		if err := GetSqrtRatioAtTick(e, &tmp); err != nil {
			return err
		}
		next = splitFloat(&tmp)
	}
	l0, l1 := liquidity.Float64()*q96F, liquidity.Float64()/q96F
	fee, feeDenom := float64(p.Fee), float64(maxFeeInt-p.Fee)
	cur := run.next
	d := (cur.hi - next.hi) + (cur.lo - next.lo)
	if !zeroForOne {
		d = -d
	}
	amount0, amount1 := l0*d*cur.inv*next.inv, l1*d
	in, out := amount0, amount1
	if !zeroForOne {
		in, out = amount1, amount0
	}
	in = math.Ceil(in * (1 + floatBias))
	w := runWord{in: in}
	w.inFee = in + ceilFee(in, fee, feeDenom, 1/feeDenom)
	w.out = math.Floor(out * (1 - floatBias))
	run.words = append(run.words, w)
	run.next = next
	return nil
}
