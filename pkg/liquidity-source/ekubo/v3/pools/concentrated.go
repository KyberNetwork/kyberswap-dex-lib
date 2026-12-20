package pools

import (
	"cmp"
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	ekubomath "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/quoting"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	invalidTickNumber       int32  = math.MinInt32
	tickBitmapStorageOffset int32  = 89_421_695
	maxSkipAhead            uint32 = 0x7fffffff
)

type (
	ConcentratedPoolSwapState struct {
		SqrtRatio       *uint256.Int `json:"sqrtRatio"`
		Liquidity       *uint256.Int `json:"liquidity"`
		ActiveTickIndex int          `json:"activeTickIndex"`
	}

	ConcentratedPoolState struct {
		*ConcentratedPoolSwapState
		SortedTicks []Tick   `json:"sortedTicks"`
		TickBounds  [2]int32 `json:"tickBounds"`
		ActiveTick  int32    `json:"activeTick"`
	}

	ConcentratedPool struct {
		key *ConcentratedPoolKey
		*ConcentratedPoolState
	}

	TickRPC struct {
		Number         int32    `json:"number"`
		LiquidityDelta *big.Int `json:"liquidityDelta"`
	}

	Tick struct {
		Number         int32       `json:"number"`
		LiquidityDelta *int256.Int `json:"liquidityDelta"`
	}

	nextInitializedTick struct {
		*Tick
		index     int
		sqrtRatio *uint256.Int
	}
)

func (s *ConcentratedPoolState) UpdateTick(updatedTickNumber int32, liquidityDelta *int256.Int, upper, forceInsert bool) {
	ticks := s.SortedTicks

	liquidityDelta = liquidityDelta.Clone()
	if upper {
		liquidityDelta.Neg(liquidityDelta)
	}

	nearestTickIndex := NearestInitializedTickIndex(ticks, updatedTickNumber)

	var (
		nearestTick       *Tick
		nearestTickNumber = invalidTickNumber
	)

	if nearestTickIndex != -1 {
		nearestTick = &ticks[nearestTickIndex]
		nearestTickNumber = nearestTick.Number
	}

	newTickReferenced := nearestTickNumber != updatedTickNumber || nearestTick == nil
	if newTickReferenced {
		if !forceInsert && nearestTickIndex == -1 {
			delta := ticks[0].LiquidityDelta
			delta.Add(delta, liquidityDelta)
		} else if !forceInsert && nearestTickIndex == len(ticks)-1 {
			delta := ticks[len(ticks)-1].LiquidityDelta
			delta.Add(delta, liquidityDelta)
		} else {
			insertIdx := nearestTickIndex + 1

			s.SortedTicks = slices.Insert(ticks, insertIdx, Tick{
				Number:         updatedTickNumber,
				LiquidityDelta: liquidityDelta,
			})

			if s.ActiveTick >= updatedTickNumber {
				s.ActiveTickIndex++
			}
		}
	} else {
		newDelta := nearestTick.LiquidityDelta.Add(nearestTick.LiquidityDelta, liquidityDelta)

		if newDelta.IsZero() && !slices.Contains(s.TickBounds[:], nearestTickNumber) {
			s.SortedTicks = slices.Delete(ticks, nearestTickIndex, nearestTickIndex+1)
			if s.ActiveTick >= updatedTickNumber {
				s.ActiveTickIndex--
			}
		}
	}
}

// ActiveTickOutsideTickBounds reports whether the active tick has left the window [TickBounds[0], TickBounds[1]) the
// ticks were fetched for. Outside it SortedTicks no longer describes the liquidity around the price, and the swap price
// limit derived from TickBounds lies on the wrong side of the price, so the state must be fetched again. A window that
// ends at ekubomath.MaxTick also holds a price at MaxTick, since no fetch can return a wider one.
func (s *ConcentratedPoolState) ActiveTickOutsideTickBounds() bool {
	return s.ActiveTick < s.TickBounds[0] || (s.ActiveTick >= s.TickBounds[1] && s.TickBounds[1] < ekubomath.MaxTick)
}

func (s *ConcentratedPoolState) AddLiquidityCutoffs() {
	var currentLiquidity uint256.Int
	belowActiveTick := true
	var activeTickIndex int

	// The liquidity added/removed by out-of-range initialized ticks (i.e. lower than the min checked tick number)
	var liquidityDeltaMin uint256.Int

	for i, tick := range s.SortedTicks {
		if belowActiveTick && s.ActiveTick < tick.Number {
			belowActiveTick = false

			activeTickIndex = i - 1

			liquidityDeltaMin.Sub(s.Liquidity, &currentLiquidity)

			// We now need to switch to tracking the liquidity that needs to be cut off at the max checked tick number, therefore reset to the actual liquidity
			currentLiquidity.Set(s.Liquidity)
		}

		currentLiquidity.Add(&currentLiquidity, (*uint256.Int)(tick.LiquidityDelta))
	}

	if belowActiveTick {
		activeTickIndex = len(s.SortedTicks) - 1
		liquidityDeltaMin.Sub(s.Liquidity, &currentLiquidity)
		currentLiquidity.Set(s.Liquidity)
	}

	s.ActiveTickIndex = activeTickIndex

	s.UpdateTick(s.TickBounds[0], u256.SInt256(&liquidityDeltaMin), false, true)
	s.UpdateTick(s.TickBounds[1], u256.SInt256(&currentLiquidity), true, true)
}

func (s *ConcentratedPoolState) CalcBalances() ([]uint256.Int, error) {
	stateSqrtRatio := s.SqrtRatio

	balances := make([]uint256.Int, 2)
	var liquidity, sqrtRatio, minAmount1SqrtRatio, maxAmount0SqrtRatio uint256.Int
	sqrtRatio.Set(ekubomath.MinSqrtRatio)

	for _, tick := range s.SortedTicks {
		tickSqrtRatio := ekubomath.ToSqrtRatio(tick.Number)
		minAmount1SqrtRatio.Set(u256.Min(tickSqrtRatio, stateSqrtRatio))
		maxAmount0SqrtRatio.Set(u256.Max(stateSqrtRatio, &sqrtRatio))
		if sqrtRatio.Lt(&minAmount1SqrtRatio) {
			amount1Delta, err := ekubomath.Amount1Delta(&sqrtRatio, &minAmount1SqrtRatio, &liquidity, false)
			if err != nil {
				return nil, fmt.Errorf("computing amount1 delta: %w", err)
			}
			balances[1].Add(&balances[1], amount1Delta)
		}
		if maxAmount0SqrtRatio.Lt(tickSqrtRatio) {
			amount0Delta, err := ekubomath.Amount0Delta(&maxAmount0SqrtRatio, tickSqrtRatio, &liquidity, false)
			if err != nil {
				return nil, fmt.Errorf("computing amount0 delta: %w", err)
			}
			balances[0].Add(&balances[0], amount0Delta)
		}

		sqrtRatio.Set(tickSqrtRatio)
		liquidity.Add(&liquidity, (*uint256.Int)(tick.LiquidityDelta))
	}

	return balances, nil
}

func (p *ConcentratedPool) ApplyEvent(event Event, data []byte, _ uint64) error {
	switch event {
	case EventSwapped:
		event, err := parseSwappedEventIfMatching(data, p.GetKey())
		if err != nil || event == nil {
			return err
		}

		p.ActiveTick = event.tickAfter
		p.SqrtRatio = event.sqrtRatioAfter
		p.Liquidity = event.liquidityAfter

		p.ActiveTickIndex = NearestInitializedTickIndex(p.SortedTicks, p.ActiveTick)
	case EventPositionUpdated:
		event, err := parsePositionUpdatedEventIfMatching(data, p.GetKey())
		if err != nil || event == nil {
			return err
		}

		lower, upper, liquidityDelta := event.lower, event.upper, event.liquidityDelta

		p.UpdateTick(lower, liquidityDelta, false, false)
		p.UpdateTick(upper, liquidityDelta, true, false)

		p.ActiveTickIndex = NearestInitializedTickIndex(p.SortedTicks, p.ActiveTick)

		if p.ActiveTick >= lower && p.ActiveTick < upper {
			p.Liquidity.Add(p.Liquidity, (*uint256.Int)(liquidityDelta))
		}
	default:
	}
	return nil
}

func (p *ConcentratedPool) NewBlock() {}

func (p *ConcentratedPool) GetKey() IPoolKey {
	return p.key
}

func (p *ConcentratedPool) GetState() any {
	return p.ConcentratedPoolState
}

func (p *ConcentratedPool) CloneSwapStateOnly() Pool {
	cloned := *p
	copiedConcentratedPoolState := *p.ConcentratedPoolState
	cloned.ConcentratedPoolState = &copiedConcentratedPoolState
	cloned.ConcentratedPoolSwapState = p.Clone()
	return &cloned
}

func (p *ConcentratedPool) SetSwapState(state any) {
	p.ConcentratedPoolSwapState = state.(*ConcentratedPoolSwapState)
}

// Quote keeps its loop inline: the amount-out quoter (swap_checkpoints.go) takes the same steps through
// startSwap, swapStep and swapQuote, but sharing them here costs the plain quote a few percent (calls per
// step and the swap state on the heap). The quoter's tests check that both give the same quotes.
func (p *ConcentratedPool) Quote(amount *uint256.Int, isToken1 bool) (*quoting.Quote, error) {
	var liquidity uint256.Int
	sqrtRatio := p.SqrtRatio.Clone()
	liquidity.Set(p.Liquidity)
	activeTickIndex := p.ActiveTickIndex

	isIncreasing := ekubomath.IsPriceIncreasing(amount, isToken1)

	sqrtRatioLimit := p.executedSqrtRatioLimit(isIncreasing)

	var calculatedAmount, feesPaid, amountRemaining, tmp uint256.Int
	var initializedTicksCrossed uint32 = 0
	amountRemaining.Set(amount)

	startingSqrtRatio := p.SqrtRatio

	for !amountRemaining.IsZero() && !sqrtRatio.Eq(sqrtRatioLimit) {
		var nextInitTick *nextInitializedTick
		if isIncreasing {
			nextTickIndex := activeTickIndex + 1
			if nextTickIndex < len(p.SortedTicks) {
				tick := &p.SortedTicks[nextTickIndex]
				nextInitTick = &nextInitializedTick{
					Tick:      tick,
					index:     nextTickIndex,
					sqrtRatio: ekubomath.ToSqrtRatio(tick.Number),
				}
			}
		} else if activeTickIndex != -1 {
			tick := &p.SortedTicks[activeTickIndex]
			nextInitTick = &nextInitializedTick{
				Tick:      tick,
				index:     activeTickIndex,
				sqrtRatio: ekubomath.ToSqrtRatio(tick.Number),
			}
		}

		var stepSqrtRatioLimit *uint256.Int
		if nextInitTick == nil {
			stepSqrtRatioLimit = sqrtRatioLimit
		} else {
			nextRatio := nextInitTick.sqrtRatio
			stepSqrtRatioLimit = lo.Ternary(nextRatio.Lt(sqrtRatioLimit) == isIncreasing, nextRatio, sqrtRatioLimit)
		}

		step, err := ekubomath.ComputeStep(
			sqrtRatio,
			&liquidity,
			stepSqrtRatioLimit,
			&amountRemaining,
			isToken1,
			p.key.Config.Fee,
		)
		if err != nil {
			return nil, fmt.Errorf("swap step computation: %w", err)
		}

		amountRemaining.Sub(&amountRemaining, step.ConsumedAmount)
		calculatedAmount.Add(&calculatedAmount, step.CalculatedAmount)
		feesPaid.Add(&feesPaid, step.FeeAmount)
		sqrtRatio = step.SqrtRatioNext

		if nextInitTick != nil {
			tickIndex := nextInitTick.index
			if sqrtRatio.Eq(nextInitTick.sqrtRatio) {
				if isIncreasing {
					activeTickIndex = tickIndex
				} else {
					activeTickIndex = tickIndex - 1
				}

				initializedTicksCrossed += 1

				liquidityDelta := nextInitTick.LiquidityDelta
				liquidityDeltaAbs := tmp.Abs((*uint256.Int)(liquidityDelta))
				if (liquidityDelta.Sign() > 0) == isIncreasing {
					liquidity.Add(&liquidity, liquidityDeltaAbs)
				} else {
					liquidity.Sub(&liquidity, liquidityDeltaAbs)
					if liquidity.Sign() < 0 {
						return nil, fmt.Errorf("crossing tick %d: %w", nextInitTick.Number, ekubomath.ErrUnderflow)
					}
				}
			}
		}
	}

	tickSpacingsCrossed := ekubomath.ApproximateNumberOfTickSpacingsCrossed(startingSqrtRatio, sqrtRatio,
		p.key.Config.TypeConfig.TickSpacing)
	extraDistinctBitmapLookups := approximateExtraDistinctTickBitmapLookups(
		startingSqrtRatio,
		sqrtRatio,
		p.key.Config.TypeConfig.TickSpacing,
	)

	skipAhead := suggestedSkipAhead(initializedTicksCrossed, extraDistinctBitmapLookups)

	initializedTicksCrossedSigned, extraDistinctBitmapLookupsSigned := int64(initializedTicksCrossed), int64(extraDistinctBitmapLookups)

	priceLimit := ekubomath.FixedSqrtRatioToFloat(sqrtRatioLimit, isIncreasing)

	return &quoting.Quote{
		ConsumedAmount:   amountRemaining.Sub(amount, &amountRemaining),
		CalculatedAmount: &calculatedAmount,
		FeesPaid:         &feesPaid,
		Gas: quoting.BaseGasCostOfOneConcentratedLiquiditySwap +
			initializedTicksCrossedSigned*quoting.GasCostOfOneInitializedTickCrossed +
			extraDistinctBitmapLookupsSigned*quoting.GasCostOfOneExtraTickBitmapSload +
			(initializedTicksCrossedSigned+extraDistinctBitmapLookupsSigned)*quoting.GasCostOfOneExtraConcentratedMathRound,
		SwapInfo: quoting.SwapInfo{
			SkipAhead:  skipAhead,
			IsToken1:   isToken1,
			PriceLimit: priceLimit,
			SwapStateAfter: NewConcentratedPoolSwapState(
				sqrtRatio,
				&liquidity,
				activeTickIndex,
			),
			TickSpacingsCrossed: tickSpacingsCrossed,
		},
	}, nil
}

// concentratedSwap is a swap of Quote between two steps of its loop, as the amount-out quoter takes it:
// amountRemaining of amount is left.
type concentratedSwap struct {
	amount, sqrtRatioLimit  *uint256.Int
	isToken1, isIncreasing  bool
	sqrtRatio               *uint256.Int
	liquidity               uint256.Int
	activeTickIndex         int
	calculatedAmount        uint256.Int
	feesPaid                uint256.Int
	amountRemaining         uint256.Int
	initializedTicksCrossed uint32
}

func (p *ConcentratedPool) startSwap(amount *uint256.Int, isToken1 bool) concentratedSwap {
	sw := concentratedSwap{
		amount:          amount,
		isToken1:        isToken1,
		isIncreasing:    ekubomath.IsPriceIncreasing(amount, isToken1),
		sqrtRatio:       p.SqrtRatio.Clone(),
		activeTickIndex: p.ActiveTickIndex,
	}
	sw.sqrtRatioLimit = p.executedSqrtRatioLimit(sw.isIncreasing)
	sw.liquidity.Set(p.Liquidity)
	sw.amountRemaining.Set(amount)
	return sw
}

func (sw *concentratedSwap) done() bool {
	return sw.amountRemaining.IsZero() || sw.sqrtRatio.Eq(sw.sqrtRatioLimit)
}

// nextStep is the next initialized tick of the swap's next step (Tick nil if there is none) and the price
// the step goes up to. The tick is returned by value so that it stays on the caller's stack.
func (p *ConcentratedPool) nextStep(sw *concentratedSwap) (nextInitTick nextInitializedTick,
	stepSqrtRatioLimit *uint256.Int) {
	if sw.isIncreasing {
		nextTickIndex := sw.activeTickIndex + 1
		if nextTickIndex < len(p.SortedTicks) {
			tick := &p.SortedTicks[nextTickIndex]
			nextInitTick = nextInitializedTick{
				Tick:      tick,
				index:     nextTickIndex,
				sqrtRatio: ekubomath.ToSqrtRatio(tick.Number),
			}
		}
	} else if sw.activeTickIndex != -1 {
		tick := &p.SortedTicks[sw.activeTickIndex]
		nextInitTick = nextInitializedTick{
			Tick:      tick,
			index:     sw.activeTickIndex,
			sqrtRatio: ekubomath.ToSqrtRatio(tick.Number),
		}
	}

	if nextInitTick.Tick == nil {
		return nextInitTick, sw.sqrtRatioLimit
	}
	nextRatio := nextInitTick.sqrtRatio
	return nextInitTick, lo.Ternary(nextRatio.Lt(sw.sqrtRatioLimit) == sw.isIncreasing, nextRatio, sw.sqrtRatioLimit)
}

// swapStep takes the swap's next step.
func (p *ConcentratedPool) swapStep(sw *concentratedSwap) error {
	nextInitTick, stepSqrtRatioLimit := p.nextStep(sw)
	step, err := ekubomath.ComputeStep(
		sw.sqrtRatio,
		&sw.liquidity,
		stepSqrtRatioLimit,
		&sw.amountRemaining,
		sw.isToken1,
		p.key.Config.Fee,
	)
	if err != nil {
		return fmt.Errorf("swap step computation: %w", err)
	}
	return p.applyStep(sw, &nextInitTick, step)
}

// applyStep moves the swap by step, the next step's result; nextInitTick is nextStep's (Tick nil if none).
func (p *ConcentratedPool) applyStep(sw *concentratedSwap, nextInitTick *nextInitializedTick,
	step *ekubomath.SwapResult) error {
	var tmp uint256.Int
	sw.amountRemaining.Sub(&sw.amountRemaining, step.ConsumedAmount)
	sw.calculatedAmount.Add(&sw.calculatedAmount, step.CalculatedAmount)
	sw.feesPaid.Add(&sw.feesPaid, step.FeeAmount)
	sw.sqrtRatio = step.SqrtRatioNext

	if nextInitTick.Tick != nil {
		tickIndex := nextInitTick.index
		if sw.sqrtRatio.Eq(nextInitTick.sqrtRatio) {
			if sw.isIncreasing {
				sw.activeTickIndex = tickIndex
			} else {
				sw.activeTickIndex = tickIndex - 1
			}

			sw.initializedTicksCrossed += 1

			liquidityDelta := nextInitTick.LiquidityDelta
			liquidityDeltaAbs := tmp.Abs((*uint256.Int)(liquidityDelta))
			if (liquidityDelta.Sign() > 0) == sw.isIncreasing {
				sw.liquidity.Add(&sw.liquidity, liquidityDeltaAbs)
			} else {
				sw.liquidity.Sub(&sw.liquidity, liquidityDeltaAbs)
				if sw.liquidity.Sign() < 0 {
					return fmt.Errorf("crossing tick %d: %w", nextInitTick.Number, ekubomath.ErrUnderflow)
				}
			}
		}
	}
	return nil
}

// swapQuote is the quote of a swap whose loop is over.
func (p *ConcentratedPool) swapQuote(sw *concentratedSwap) *quoting.Quote {
	startingSqrtRatio, sqrtRatio, sqrtRatioLimit := p.SqrtRatio, sw.sqrtRatio, sw.sqrtRatioLimit
	tickSpacingsCrossed := ekubomath.ApproximateNumberOfTickSpacingsCrossed(startingSqrtRatio, sqrtRatio,
		p.key.Config.TypeConfig.TickSpacing)
	extraDistinctBitmapLookups := approximateExtraDistinctTickBitmapLookups(
		startingSqrtRatio,
		sqrtRatio,
		p.key.Config.TypeConfig.TickSpacing,
	)

	skipAhead := suggestedSkipAhead(sw.initializedTicksCrossed, extraDistinctBitmapLookups)

	initializedTicksCrossedSigned, extraDistinctBitmapLookupsSigned := int64(sw.initializedTicksCrossed), int64(extraDistinctBitmapLookups)

	priceLimit := ekubomath.FixedSqrtRatioToFloat(sqrtRatioLimit, sw.isIncreasing)

	return &quoting.Quote{
		ConsumedAmount:   sw.amountRemaining.Sub(sw.amount, &sw.amountRemaining),
		CalculatedAmount: &sw.calculatedAmount,
		FeesPaid:         &sw.feesPaid,
		Gas: quoting.BaseGasCostOfOneConcentratedLiquiditySwap +
			initializedTicksCrossedSigned*quoting.GasCostOfOneInitializedTickCrossed +
			extraDistinctBitmapLookupsSigned*quoting.GasCostOfOneExtraTickBitmapSload +
			(initializedTicksCrossedSigned+extraDistinctBitmapLookupsSigned)*quoting.GasCostOfOneExtraConcentratedMathRound,
		SwapInfo: quoting.SwapInfo{
			SkipAhead:  skipAhead,
			IsToken1:   sw.isToken1,
			PriceLimit: priceLimit,
			SwapStateAfter: NewConcentratedPoolSwapState(
				sqrtRatio,
				&sw.liquidity,
				sw.activeTickIndex,
			),
			TickSpacingsCrossed: tickSpacingsCrossed,
		},
	}
}

// executedSqrtRatioLimit is the price the swap is executed up to (SwapInfo.PriceLimit, in fixed point): one tick
// past the bound of the ticks the state was fetched on, or the global limit where the bound is at it. The quote
// stops there too, so that past the known liquidity it reports a partial fill with the gas and the state of the
// swap that is executed, not a walk through empty ticks to the global limit.
func (p *ConcentratedPool) executedSqrtRatioLimit(isIncreasing bool) *uint256.Int {
	if isIncreasing {
		if upperTickBound := p.TickBounds[1] + 1; upperTickBound < ekubomath.MaxTick {
			return ekubomath.ToSqrtRatio(upperTickBound)
		}
		return ekubomath.MaxSqrtRatio
	}
	if lowerTickBound := p.TickBounds[0] - 1; lowerTickBound > ekubomath.MinTick {
		return ekubomath.ToSqrtRatio(lowerTickBound)
	}
	return ekubomath.MinSqrtRatio
}

func (s *ConcentratedPoolSwapState) Clone() *ConcentratedPoolSwapState {
	return NewConcentratedPoolSwapState(s.SqrtRatio.Clone(), s.Liquidity.Clone(), s.ActiveTickIndex)
}

func NewConcentratedPoolSwapState(sqrtRatio, liquidity *uint256.Int, activeTickIndex int) *ConcentratedPoolSwapState {
	return &ConcentratedPoolSwapState{
		SqrtRatio:       sqrtRatio,
		Liquidity:       liquidity,
		ActiveTickIndex: activeTickIndex,
	}
}

func NewConcentratedPoolState(swapState *ConcentratedPoolSwapState, sortedTicks []Tick, tickBounds [2]int32, activeTick int32) *ConcentratedPoolState {
	return &ConcentratedPoolState{
		ConcentratedPoolSwapState: swapState,
		SortedTicks:               sortedTicks,
		TickBounds:                tickBounds,
		ActiveTick:                activeTick,
	}
}

func NewConcentratedPool(key *ConcentratedPoolKey, state *ConcentratedPoolState) *ConcentratedPool {
	return &ConcentratedPool{
		key:                   key,
		ConcentratedPoolState: state,
	}
}

func NearestInitializedTickIndex(sortedTicks []Tick, tickNumber int32) int {
	idx, found := slices.BinarySearchFunc(sortedTicks, tickNumber, func(tick Tick, tickNumber int32) int {
		return cmp.Compare(tick.Number, tickNumber)
	})

	if !found {
		idx--
	}

	return idx
}

func approximateExtraDistinctTickBitmapLookups(startingSqrtRatio, endingSqrtRatio *uint256.Int, tickSpacing uint32) uint32 {
	startWord := bitmapWordFromSqrtRatio(startingSqrtRatio, int32(tickSpacing))
	endWord := bitmapWordFromSqrtRatio(endingSqrtRatio, int32(tickSpacing))

	if startWord > endWord {
		return startWord - endWord
	}

	return endWord - startWord
}

func bitmapWordFromSqrtRatio(sqrtRatio *uint256.Int, tickSpacing int32) uint32 {
	tick := ekubomath.ApproximateSqrtRatioToTick(sqrtRatio)

	compressedTick := tick / tickSpacing
	if tick%tickSpacing < 0 {
		compressedTick--
	}

	return uint32(compressedTick+tickBitmapStorageOffset) >> 8
}

func suggestedSkipAhead(initializedTicksCrossed uint32, extraDistinctBitmapLookups uint32) uint32 {
	denominator := initializedTicksCrossed
	if denominator == 0 {
		denominator = 1
	}

	skipAhead := extraDistinctBitmapLookups / denominator
	if skipAhead > maxSkipAhead {
		return maxSkipAhead
	}

	return skipAhead
}
