package swap

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/iziswap/library/calc"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/iziswap/library/swapmath"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/iziswap/library/utils"
)

// SwapLoop is an exact-input swap (SwapX2Y, SwapY2X) between two turns of its loop: Step takes one turn,
// and the swap is over once Done. Clone keeps a state to go on from later, with another amount left.
type SwapLoop struct {
	// Amount is the amount left to swap; AmountX and AmountY are what the swap has taken and given so far.
	Amount, AmountX, AmountY *uint256.Int

	x2y           bool
	limitPt       int // lowPt or highPt
	currentPoint  int
	sqrtPrice96   *uint256.Int
	liquidity     *uint256.Int
	liquidityX    *uint256.Int
	finished      bool
	done          bool
	crossedPoints int64
	orderData     OrderData

	sqrtRate96 *uint256.Int // read only, shared by clones
	pointDelta int
	fee        int
}

// sqrtRate96 is calc.GetSqrtPrice(1), which every swap reads and none changes, so swaps share it.
var sqrtRate96, _ = calc.GetSqrtPrice(1)

// NewSwapLoop starts a swap of amount, which it takes and changes, from pool's state down to lowPt
// (x2y) or up to highPt.
func NewSwapLoop(amount *uint256.Int, limitPt int, pool PoolInfoU256, x2y bool) *SwapLoop {
	s := new(SwapLoop)
	s.init(amount, limitPt, pool, x2y)
	return s
}

// init sets s to NewSwapLoop(amount, limitPt, pool, x2y), so that a swap run once can keep s on its stack.
func (s *SwapLoop) init(amount *uint256.Int, limitPt int, pool PoolInfoU256, x2y bool) {
	*s = SwapLoop{
		Amount:       amount,
		AmountX:      uint256.NewInt(0),
		AmountY:      uint256.NewInt(0),
		x2y:          x2y,
		currentPoint: pool.CurrentPoint,
		liquidityX:   new(uint256.Int).Set(pool.LiquidityX),
		liquidity:    new(uint256.Int).Set(pool.Liquidity),
		pointDelta:   pool.PointDelta,
		fee:          pool.Fee,
	}
	s.sqrtPrice96, _ = calc.GetSqrtPrice(pool.CurrentPoint)
	s.sqrtRate96 = sqrtRate96
	if x2y {
		s.limitPt = max(limitPt, pool.LeftMostPt)
		s.orderData = InitX2Y(pool.Liquidities, pool.LimitOrders, pool.CurrentPoint)
	} else {
		s.limitPt = min(limitPt, pool.RightMostPt)
		s.orderData = InitY2X(pool.Liquidities, pool.LimitOrders, pool.CurrentPoint)
	}
}

// Done is whether the swap is over.
func (s *SwapLoop) Done() bool { return s.done }

// Finished is whether the swap ran out of amount.
func (s *SwapLoop) Finished() bool { return s.finished }

// Step takes the loop's next turn.
func (s *SwapLoop) Step() {
	if s.x2y {
		s.stepX2Y()
	} else {
		s.stepY2X()
	}
}

// Run takes the loop's turns until the swap is over.
func (s *SwapLoop) Run() SwapResult {
	for !s.done {
		s.Step()
	}
	return s.Result()
}

// Result is the swap's result so far.
func (s *SwapLoop) Result() SwapResult {
	return SwapResult{
		CurrentPoint:  s.currentPoint,
		Liquidity:     s.liquidity,
		LiquidityX:    s.liquidityX,
		AmountX:       s.AmountX,
		AmountY:       s.AmountY,
		CrossedPoints: s.crossedPoints,
	}
}

// Clone is a copy of s that shares none of its numbers with s.
func (s *SwapLoop) Clone() *SwapLoop {
	c := *s
	c.Amount = cloneU256(s.Amount)
	c.AmountX, c.AmountY = cloneU256(s.AmountX), cloneU256(s.AmountY)
	c.sqrtPrice96 = cloneU256(s.sqrtPrice96)
	c.liquidity, c.liquidityX = cloneU256(s.liquidity), cloneU256(s.liquidityX)
	return &c
}

// SameAs is whether s and o are the same swap state but for the amount left.
func (s *SwapLoop) SameAs(o *SwapLoop) bool {
	return s.currentPoint == o.currentPoint && s.finished == o.finished && s.done == o.done &&
		s.crossedPoints == o.crossedPoints && s.orderData.LiquidityIdx == o.orderData.LiquidityIdx &&
		s.orderData.LimitOrderIdx == o.orderData.LimitOrderIdx && s.AmountX.Eq(o.AmountX) &&
		s.AmountY.Eq(o.AmountY) && eqU256(s.sqrtPrice96, o.sqrtPrice96) &&
		eqU256(s.liquidity, o.liquidity) && eqU256(s.liquidityX, o.liquidityX)
}

func cloneU256(x *uint256.Int) *uint256.Int {
	if x == nil {
		return nil
	}
	return new(uint256.Int).Set(x)
}

func eqU256(a, b *uint256.Int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Eq(b)
}

// feeOf sets z to the fee on cost and returns it.
func (s *SwapLoop) feeOf(z, cost, amountNoFee *uint256.Int) *uint256.Int {
	fee := s.fee
	if cost.Cmp(amountNoFee) >= 0 {
		return z.Sub(s.Amount, cost)
	}
	// cost <= uint128.max
	var feeU, rateU, product, mod uint256.Int
	feeU.SetUint64(uint64(fee))
	rateU.SetUint64(uint64(1e6 - fee))
	product.Mul(cost, &feeU)
	z.Div(&product, &rateU)
	mod.Mod(&product, &rateU)
	if mod.Sign() > 0 {
		z.AddUint64(z, 1)
	}
	return z
}

// amountNoFee sets z to what is left of the amount after the fee and returns it.
func (s *SwapLoop) amountNoFee(z *uint256.Int) *uint256.Int {
	// amount <= uint128.max
	var rate uint256.Int
	z.Mul(s.Amount, rate.SetUint64(uint64(1e6-s.fee)))
	return z.Div(z, rate.SetUint64(1e6))
}

func (s *SwapLoop) stepY2X() {
	if !(s.currentPoint < s.limitPt && !s.finished) {
		s.done = true
		return
	}
	orderData := &s.orderData
	if orderData.IsLimitOrder(s.currentPoint) {
		var noFee, fee uint256.Int
		amountNoFee := s.amountNoFee(&noFee)
		if amountNoFee.Sign() > 0 {
			// clear limit order first
			currX := orderData.UnsafeGetLimitSellingX()
			costY, acquireX := swapmath.Y2XAtPrice(amountNoFee, s.sqrtPrice96, currX)
			if acquireX.Cmp(currX) < 0 || costY.Cmp(amountNoFee) >= 0 {
				s.finished = true
			}
			feeAmount := s.feeOf(&fee, costY, amountNoFee)
			s.Amount.Sub(s.Amount, new(uint256.Int).Add(costY, feeAmount))
			s.AmountY.Add(s.AmountY, new(uint256.Int).Add(costY, feeAmount))
			s.AmountX.Add(s.AmountX, acquireX)
			orderData.ConsumeLimitOrder(true)
		} else {
			s.finished = true
		}
	}

	if s.finished {
		s.done = true
		return
	}

	nextPoint := min(orderData.MoveY2X(s.currentPoint, s.pointDelta), s.limitPt)

	// in [st.currentPoint, nextPoint)
	if s.liquidity.Sign() == 0 {
		// no liquidity in the range [st.currentPoint, nextPoint)
		s.currentPoint = nextPoint
		s.sqrtPrice96, _ = calc.GetSqrtPrice(s.currentPoint)
		if orderData.IsLiquidity(s.currentPoint) {
			delta := orderData.UnsafeGetDeltaLiquidity()
			s.liquidity.Add(s.liquidity, delta)
			s.liquidityX = s.liquidity
		}
	} else {
		var noFee, fee uint256.Int
		amountNoFee := s.amountNoFee(&noFee)
		if amountNoFee.Sign() > 0 {
			st := utils.State{
				LiquidityX:   new(uint256.Int).Set(s.liquidityX),
				Liquidity:    new(uint256.Int).Set(s.liquidity),
				CurrentPoint: s.currentPoint,
				SqrtPrice96:  s.sqrtPrice96,
			}
			retState := swapmath.Y2XRange(st, nextPoint, s.sqrtRate96, new(uint256.Int).Set(amountNoFee))
			s.crossedPoints++

			s.finished = retState.Finished
			feeAmount := s.feeOf(&fee, retState.CostY, amountNoFee)

			s.AmountX.Add(s.AmountX, retState.AcquireX)
			s.AmountY.Add(s.AmountY, new(uint256.Int).Add(retState.CostY, feeAmount))
			s.Amount.Sub(s.Amount, new(uint256.Int).Add(retState.CostY, feeAmount))

			s.currentPoint = retState.FinalPt
			s.sqrtPrice96 = retState.SqrtFinalPrice96
			s.liquidityX = retState.LiquidityX
		} else {
			s.finished = true
		}

		if s.currentPoint == nextPoint {
			if orderData.IsLiquidity(nextPoint) {
				delta := orderData.UnsafeGetDeltaLiquidity()
				s.liquidity.Add(s.liquidity, delta)
			}
			s.liquidityX = s.liquidity
		}
	}
}

func (s *SwapLoop) stepX2Y() {
	if !(s.limitPt <= s.currentPoint && !s.finished) {
		s.done = true
		return
	}
	orderData := &s.orderData
	if orderData.IsLimitOrder(s.currentPoint) {
		var noFee, fee uint256.Int
		amountNoFee := s.amountNoFee(&noFee)
		if amountNoFee.Sign() > 0 {
			currY := orderData.UnsafeGetLimitSellingY()
			costX, acquireY := swapmath.X2YAtPrice(amountNoFee, s.sqrtPrice96, currY)

			if acquireY.Cmp(currY) < 0 || costX.Cmp(amountNoFee) >= 0 {
				s.finished = true
			}

			feeAmount := s.feeOf(&fee, costX, amountNoFee)

			s.Amount.Sub(s.Amount, costX)
			s.Amount.Sub(s.Amount, feeAmount)
			s.AmountX.Add(s.AmountX, costX)
			s.AmountX.Add(s.AmountX, feeAmount)
			s.AmountY.Add(s.AmountY, acquireY)

			orderData.ConsumeLimitOrder(false)
		} else {
			s.finished = true
		}
	}

	if s.finished {
		s.done = true
		return
	}

	searchStart := s.currentPoint - 1

	// step2: clear the liquidity if the currentPoint is an endpoint
	if orderData.IsLiquidity(s.currentPoint) {
		var noFee, fee uint256.Int
		amountNoFee := s.amountNoFee(&noFee)
		if amountNoFee.Sign() > 0 {
			if s.liquidity.Sign() > 0 {
				st := utils.State{
					LiquidityX:   new(uint256.Int).Set(s.liquidityX),
					Liquidity:    new(uint256.Int).Set(s.liquidity),
					CurrentPoint: s.currentPoint,
					SqrtPrice96:  s.sqrtPrice96,
				}
				retState := swapmath.X2YRange(st, s.currentPoint, s.sqrtRate96, new(uint256.Int).Set(amountNoFee))
				s.crossedPoints++
				s.finished = retState.Finished

				feeAmount := s.feeOf(&fee, retState.CostX, amountNoFee)

				s.AmountX.Add(s.AmountX, retState.CostX)
				s.AmountX.Add(s.AmountX, feeAmount)
				s.AmountY.Add(s.AmountY, retState.AcquireY)
				s.Amount.Sub(s.Amount, retState.CostX)
				s.Amount.Sub(s.Amount, feeAmount)
				s.currentPoint = retState.FinalPt
				s.sqrtPrice96 = retState.SqrtFinalPrice96
				s.liquidityX = retState.LiquidityX
			}
			if !s.finished {
				delta := orderData.UnsafeGetDeltaLiquidity()
				s.liquidity.Sub(s.liquidity, delta)
				s.currentPoint -= 1
				s.sqrtPrice96, _ = calc.GetSqrtPrice(s.currentPoint)
				s.liquidityX.SetUint64(0)
			}
		} else {
			s.finished = true
		}
	}

	if s.finished || s.currentPoint < s.limitPt {
		s.done = true
		return
	}

	nextPt := max(orderData.MoveX2Y(searchStart, s.pointDelta), s.limitPt)

	if s.liquidity.Sign() == 0 {
		// no liquidity in the range [nextPt, st.currentPoint]
		s.currentPoint = nextPt
		s.sqrtPrice96, _ = calc.GetSqrtPrice(s.currentPoint)
	} else {
		var noFee, fee uint256.Int
		amountNoFee := s.amountNoFee(&noFee)
		if amountNoFee.Sign() > 0 {
			st := utils.State{
				LiquidityX:   new(uint256.Int).Set(s.liquidityX),
				Liquidity:    new(uint256.Int).Set(s.liquidity),
				CurrentPoint: s.currentPoint,
				SqrtPrice96:  s.sqrtPrice96,
			}
			retState := swapmath.X2YRange(st, nextPt, s.sqrtRate96, new(uint256.Int).Set(amountNoFee))
			s.crossedPoints++
			s.finished = retState.Finished
			feeAmount := s.feeOf(&fee, retState.CostX, amountNoFee)
			s.AmountY.Add(s.AmountY, retState.AcquireY)
			s.AmountX.Add(s.AmountX, retState.CostX)
			s.AmountX.Add(s.AmountX, feeAmount)
			s.Amount.Sub(s.Amount, retState.CostX)
			s.Amount.Sub(s.Amount, feeAmount)

			s.currentPoint = retState.FinalPt
			s.sqrtPrice96 = retState.SqrtFinalPrice96
			s.liquidityX = retState.LiquidityX
		} else {
			s.finished = true
		}
	}

	if s.currentPoint <= s.limitPt {
		s.done = true
	}
}
