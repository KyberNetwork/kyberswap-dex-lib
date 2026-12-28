package efficientprop

import (
	"errors"
	"math/big"
	"slices"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var _ pool.IPoolExactOutSimulator = (*PoolSimulator)(nil)

// partialFillMargin is the part of the largest input a side takes that a partial fill leaves out, one in this many: 100
// parts per million. The door refuses an input a unit past what the side has left, so a leg planned at that size would
// revert its route wherever its share of the route is rounded up. It holds no later hop that is paid more than planned.
const partialFillMargin = 10_000

// CanSwapFrom lists the tokens this listing can pay out when swapping from address.
// Dark, empty, custody-starved (non-routed), and already-filled directions are omitted.
func (s *PoolSimulator) CanSwapFrom(address string) []string {
	i := s.GetTokenIndex(address)
	if i < 0 || !s.canSwap(i) {
		return nil
	}
	return []string{s.Info.Tokens[1-i]}
}

// CanSwapTo lists the tokens this listing accepts as input when swapping into address.
// Dark, empty, custody-starved (non-routed), and already-filled directions are omitted.
func (s *PoolSimulator) CanSwapTo(address string) []string {
	j := s.GetTokenIndex(address)
	if j < 0 || !s.canSwap(1-j) {
		return nil
	}
	return []string{s.Info.Tokens[1-j]}
}

func (s *PoolSimulator) canSwap(in int) bool {
	c := &s.curves[in]
	if len(c.x) == 0 || s.filled[in] {
		return false
	}
	if s.credit && c.from < len(c.x) {
		return true
	}
	return !c.y[0].Gt(&s.custody[1-in])
}

// CalcAmountIn is the exact-out inverse of CalcAmountOut: it returns the minimal TokenAmountIn for
// which CalcAmountOut delivers at least TokenAmountOut, or a partial fill with
// RemainingTokenAmountOut when liquidity or a swap limit caps the output, a margin under the most the
// side takes (partialFillMargin). Every candidate input is
// evaluated through the public CalcAmountOut entry so exact-in pricing, rounding, custody, limits,
// staleness, and credit routing apply identically without duplicating curve.quote.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	in, out := s.GetTokenIndex(params.TokenIn), s.GetTokenIndex(params.TokenAmountOut.Token)
	if in < 0 || out < 0 || in == out {
		return nil, ladder.ErrInvalidToken
	}
	if s.staleCheck && !s.validAtMs(uint64(time.Now().UnixMilli())) {
		return nil, ladder.ErrStale
	}
	if s.filled[in] {
		return nil, ErrSecondFill
	}
	wantBig := params.TokenAmountOut.Amount
	if wantBig == nil || wantBig.Sign() <= 0 {
		return nil, ladder.ErrNoQuote
	}
	c := &s.curves[in]
	m := len(c.x)
	if m == 0 {
		return nil, ladder.ErrNoQuote
	}
	wantU, wantOverflow := uint256.FromBig(wantBig)

	quote := func(x *uint256.Int) (*pool.CalcAmountOutResult, uint256.Int, error) {
		res, err := s.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: params.TokenIn, Amount: x.ToBig()},
			TokenOut:      params.TokenAmountOut.Token,
			Limit:         params.Limit,
		})
		if err != nil {
			return nil, uint256.Int{}, err
		}
		var y uint256.Int
		if y.SetFromBig(res.TokenAmountOut.Amount) {
			return nil, uint256.Int{}, ErrInvalidState
		}
		return res, y, nil
	}

	isFatal := func(err error) bool {
		return errors.Is(err, ladder.ErrStale) || errors.Is(err, ErrSecondFill) ||
			errors.Is(err, ladder.ErrInvalidToken) || errors.Is(err, ErrInvalidState)
	}

	covers := func(y *uint256.Int) bool {
		return !wantOverflow && !y.Lt(wantU)
	}

	buildResult := func(x *uint256.Int, res *pool.CalcAmountOutResult, gotOut *uint256.Int) *pool.CalcAmountInResult {
		var rem *pool.TokenAmount
		if wantOverflow {
			rem = &pool.TokenAmount{
				Token:  params.TokenAmountOut.Token,
				Amount: new(big.Int).Sub(wantBig, gotOut.ToBig()),
			}
		} else if gotOut.Lt(wantU) {
			var diff uint256.Int
			diff.Sub(wantU, gotOut)
			rem = &pool.TokenAmount{
				Token:  params.TokenAmountOut.Token,
				Amount: diff.ToBig(),
			}
		}
		return &pool.CalcAmountInResult{
			TokenAmountIn:           &pool.TokenAmount{Token: params.TokenIn, Amount: x.ToBig()},
			RemainingTokenAmountOut: rem,
			Fee:                     res.Fee,
			Gas:                     res.Gas,
			SwapInfo:                res.SwapInfo,
		}
	}

	// minInputInRange finds the minimal x in [c.x[startIdx], xHi] such that quote(x) >= target,
	// assuming every x in that contiguous single-regime interval succeeds and is monotonically
	// non-decreasing, with c.x[startIdx] <= c.x[endIdx] <= xHi and quote(xHi) = yHi >= target.
	minInputInRange := func(
		startIdx, endIdx int,
		xHi *uint256.Int,
		resHi *pool.CalcAmountOutResult,
		yHi, target *uint256.Int,
	) (uint256.Int, *pool.CalcAmountOutResult, uint256.Int, error) {
		if c.x[startIdx].Eq(xHi) {
			return *xHi, resHi, *yHi, nil
		}
		resS, yS, err := quote(&c.x[startIdx])
		if err != nil {
			return uint256.Int{}, nil, uint256.Int{}, err
		}
		if !yS.Lt(target) {
			return c.x[startIdx], resS, yS, nil
		}

		var xLo, yLo, xBound, yBound uint256.Int
		var resBound *pool.CalcAmountOutResult

		if endIdx == startIdx {
			xLo.Set(&c.x[startIdx])
			yLo.Set(&yS)
			xBound.Set(xHi)
			resBound, yBound = resHi, *yHi
		} else {
			var resE *pool.CalcAmountOutResult
			var yE uint256.Int
			if xHi.Eq(&c.x[endIdx]) {
				resE, yE = resHi, *yHi
			} else {
				resE, yE, err = quote(&c.x[endIdx])
				if err != nil {
					return uint256.Int{}, nil, uint256.Int{}, err
				}
			}
			if yE.Lt(target) {
				xLo.Set(&c.x[endIdx])
				yLo.Set(&yE)
				xBound.Set(xHi)
				resBound, yBound = resHi, *yHi
			} else {
				// Binary search sampled points in [startIdx+1, endIdx] for first y >= target.
				loIdx, hiIdx := startIdx+1, endIdx
				resBound, yBound = resE, yE
				for loIdx < hiIdx {
					midIdx := loIdx + (hiIdx-loIdx)/2
					rm, ym, err := quote(&c.x[midIdx])
					if err != nil {
						return uint256.Int{}, nil, uint256.Int{}, err
					}
					if !ym.Lt(target) {
						hiIdx = midIdx
						resBound, yBound = rm, ym
					} else {
						loIdx = midIdx + 1
					}
				}
				xLo.Set(&c.x[hiIdx-1])
				if hiIdx-1 == startIdx {
					yLo.Set(&yS)
				} else {
					_, yLo, err = quote(&xLo)
					if err != nil {
						return uint256.Int{}, nil, uint256.Int{}, err
					}
				}
				xBound.Set(&c.x[hiIdx])
			}
		}

		// Find minimal x in [xLo + 1, xBound] with quote(x) >= target.
		var one, lo, hi uint256.Int
		one.SetOne()
		lo.Add(&xLo, &one)
		hi.Set(&xBound)
		if lo.Eq(&hi) {
			return hi, resBound, yBound, nil
		}

		// Fast path for flat (!chord) spans and exact upper-endpoint hits: if hi - 1 falls short,
		// hi is minimal in one probe.
		var prev uint256.Int
		prev.Sub(&hi, &one)
		rp, yp, err := quote(&prev)
		if err != nil {
			return uint256.Int{}, nil, uint256.Int{}, err
		}
		if yp.Lt(target) {
			return hi, resBound, yBound, nil
		}
		hi.Set(&prev)
		resBound, yBound = rp, yp
		if lo.Eq(&hi) {
			return hi, resBound, yBound, nil
		}

		// Linear heuristic guess followed by exponential bracketing and exact binary search.
		var dt, dx, dy, offset, guess uint256.Int
		dt.Sub(target, &yLo)
		dx.Sub(&hi, &xLo)
		dy.Sub(&yBound, &yLo)
		if !dy.IsZero() {
			big256.MulDivUp(&offset, &dt, &dx, &dy)
			guess.Add(&xLo, &offset)
		}
		if guess.Lt(&lo) || guess.Gt(&hi) {
			guess.Sub(&hi, &lo)
			guess.Rsh(&guess, 1)
			guess.Add(&guess, &lo)
		}
		rg, yg, err := quote(&guess)
		if err != nil {
			return uint256.Int{}, nil, uint256.Int{}, err
		}
		if !yg.Lt(target) {
			hi.Set(&guess)
			resBound, yBound = rg, yg
			var step, probe, span uint256.Int
			step.SetOne()
			for hi.Gt(&lo) {
				span.Sub(&hi, &lo)
				if step.Gt(&span) {
					probe.Set(&lo)
				} else {
					probe.Sub(&hi, &step)
				}
				rProbe, yProbe, err := quote(&probe)
				if err != nil {
					return uint256.Int{}, nil, uint256.Int{}, err
				}
				if yProbe.Lt(target) {
					lo.Add(&probe, &one)
					break
				}
				hi.Set(&probe)
				resBound, yBound = rProbe, yProbe
				if probe.Eq(&lo) {
					break
				}
				step.Lsh(&step, 1)
			}
		} else {
			lo.Add(&guess, &one)
			var step, probe, span uint256.Int
			step.SetOne()
			for lo.Lt(&hi) {
				span.Sub(&hi, &lo)
				if step.Gt(&span) {
					break
				}
				probe.Add(&lo, &step)
				probe.Sub(&probe, &one)
				if !probe.Lt(&hi) {
					break
				}
				rProbe, yProbe, err := quote(&probe)
				if err != nil {
					return uint256.Int{}, nil, uint256.Int{}, err
				}
				if !yProbe.Lt(target) {
					hi.Set(&probe)
					resBound, yBound = rProbe, yProbe
					break
				}
				lo.Add(&probe, &one)
				step.Lsh(&step, 1)
			}
		}

		for lo.Lt(&hi) {
			var mid uint256.Int
			mid.Sub(&hi, &lo)
			mid.Rsh(&mid, 1)
			mid.Add(&mid, &lo)
			rm, ym, err := quote(&mid)
			if err != nil {
				return uint256.Int{}, nil, uint256.Int{}, err
			}
			if !ym.Lt(target) {
				hi.Set(&mid)
				resBound, yBound = rm, ym
			} else {
				lo.Add(&mid, &one)
			}
		}
		return hi, resBound, yBound, nil
	}

	// partial is the fill of a wanted output that the run of points from startIdx does not reach, xTop the most input
	// it takes: the least input paying what the input a margin under xTop pays. Nil where the margin leaves no input
	// of the run.
	partial := func(startIdx int, xTop *uint256.Int) (*pool.CalcAmountInResult, error) {
		var x, margin uint256.Int
		margin.AddUint64(xTop, partialFillMargin-1) // both below 2^maxPointBits
		margin.Div(&margin, uint256.NewInt(partialFillMargin))
		x.Sub(xTop, &margin)
		if x.Lt(&c.x[startIdx]) {
			return nil, nil
		}
		res, y, err := quote(&x)
		if err != nil {
			return nil, err
		}
		endIdx := startIdx
		for endIdx+1 < m && !c.x[endIdx+1].Gt(&x) {
			endIdx++
		}
		xMin, rMin, yMin, err := minInputInRange(startIdx, endIdx, &x, res, &y, &y)
		if err != nil {
			return nil, err
		}
		return buildResult(&xMin, rMin, &yMin), nil
	}

	// Regime 1: custody points [0, c.from-1], split across any interior gas-class step gaps.
	type partialCandidate struct {
		startIdx int
		xTop     uint256.Int
		yTop     uint256.Int
	}
	var (
		hasCustody     bool
		custCandidates []partialCandidate
		custYMax       uint256.Int
		custErr        error
	)
	if c.from > 0 {
		for _, reg := range c.regimes(0, c.from-1) {
			rStart, rEnd := reg[0], reg[1]
			r0, y0, err := quote(&c.x[rStart])
			if err != nil {
				if isFatal(err) {
					return nil, err
				}
				if custErr == nil {
					custErr = err
				}
				continue
			}
			if covers(&y0) {
				return buildResult(&c.x[rStart], r0, &y0), nil
			}
			hiIdx := rStart
			resMax, yMax := r0, y0
			if rEnd > rStart {
				rTop, yTop, err := quote(&c.x[rEnd])
				if err == nil {
					hiIdx = rEnd
					resMax, yMax = rTop, yTop
				} else if isFatal(err) {
					return nil, err
				} else {
					loS, hiS := rStart, rEnd-1
					for loS < hiS {
						mid := loS + (hiS-loS+1)/2
						rm, ym, err := quote(&c.x[mid])
						if err == nil {
							loS = mid
							resMax, yMax = rm, ym
						} else if isFatal(err) {
							return nil, err
						} else {
							hiS = mid - 1
						}
					}
					hiIdx = loS
				}
			}
			var xMax uint256.Int
			xMax.Set(&c.x[hiIdx])
			if covers(&yMax) {
				xMin, rMin, yMin, err := minInputInRange(rStart, hiIdx, &xMax, resMax, &yMax, wantU)
				if err != nil {
					return nil, err
				}
				return buildResult(&xMin, rMin, &yMin), nil
			}
			// Custody or Limit may cap strictly inside (c.x[hiIdx], c.x[hiIdx+1]).
			if hiIdx+1 <= rEnd {
				var loX, hiX, one, diff, mid uint256.Int
				one.SetOne()
				loX.Set(&c.x[hiIdx])
				hiX.Set(&c.x[hiIdx+1])
				for {
					diff.Sub(&hiX, &loX)
					if !diff.Gt(&one) {
						break
					}
					mid.Rsh(&diff, 1)
					mid.Add(&mid, &loX)
					rm, ym, err := quote(&mid)
					if err == nil {
						loX.Set(&mid)
						resMax, yMax = rm, ym
						if covers(&ym) {
							xMax.Set(&loX)
							xMin, rMin, yMin, err := minInputInRange(rStart, hiIdx, &xMax, resMax, &yMax, wantU)
							if err != nil {
								return nil, err
							}
							return buildResult(&xMin, rMin, &yMin), nil
						}
					} else if isFatal(err) {
						return nil, err
					} else {
						hiX.Set(&mid)
					}
				}
				xMax.Set(&loX)
				if covers(&yMax) {
					xMin, rMin, yMin, err := minInputInRange(rStart, hiIdx, &xMax, resMax, &yMax, wantU)
					if err != nil {
						return nil, err
					}
					return buildResult(&xMin, rMin, &yMin), nil
				}
			}
			custCandidates = append(custCandidates, partialCandidate{startIdx: rStart, xTop: xMax, yTop: yMax})
			if !hasCustody || yMax.Gt(&custYMax) {
				hasCustody = true
				custYMax.Set(&yMax)
			}
		}
	}

	// Regime 2: routed points [c.from, m-1] on a credit listing, split across any interior gas-class step gaps.
	var routeErr error
	if s.credit && c.from < m {
		var routeCandidates []partialCandidate
		for _, reg := range c.regimes(c.from, m-1) {
			rStart, rEnd := reg[0], reg[1]
			resStart, yStart, err := quote(&c.x[rStart])
			if err != nil {
				if isFatal(err) {
					return nil, err
				}
				if routeErr == nil {
					routeErr = err
				}
				continue
			}
			if covers(&yStart) {
				return buildResult(&c.x[rStart], resStart, &yStart), nil
			}
			rTop, yTop := resStart, yStart
			if rStart < rEnd {
				rTop, yTop, err = quote(&c.x[rEnd])
				if err != nil {
					return nil, err
				}
			}
			if covers(&yTop) {
				xMin, rMin, yMin, err := minInputInRange(rStart, rEnd, &c.x[rEnd], rTop, &yTop, wantU)
				if err != nil {
					return nil, err
				}
				return buildResult(&xMin, rMin, &yMin), nil
			}
			routeCandidates = append(routeCandidates, partialCandidate{
				startIdx: rStart,
				xTop:     c.x[rEnd],
				yTop:     yTop,
			})
		}
		// Partial fill: try routed regimes in descending yTop order, returning the first non-nil result
		// above custody's ceiling (so a narrow top regime does not shadow a valid lower routed regime).
		slices.SortStableFunc(routeCandidates, func(a, b partialCandidate) int {
			return b.yTop.Cmp(&a.yTop)
		})
		for i := range routeCandidates {
			cand := &routeCandidates[i]
			if hasCustody && !cand.yTop.Gt(&custYMax) {
				break
			}
			if res, err := partial(cand.startIdx, &cand.xTop); res != nil || err != nil {
				return res, err
			}
		}
	}

	// Partial fill under the custody ceiling (descending yTop order across any own-coins sub-regimes).
	if hasCustody {
		slices.SortStableFunc(custCandidates, func(a, b partialCandidate) int {
			return b.yTop.Cmp(&a.yTop)
		})
		for i := range custCandidates {
			cand := &custCandidates[i]
			if res, err := partial(cand.startIdx, &cand.xTop); res != nil || err != nil {
				return res, err
			}
		}
		return nil, ladder.ErrNoQuote
	}
	if custErr != nil {
		return nil, custErr
	}
	if routeErr != nil {
		return nil, routeErr
	}
	return nil, ladder.ErrNoQuote
}
