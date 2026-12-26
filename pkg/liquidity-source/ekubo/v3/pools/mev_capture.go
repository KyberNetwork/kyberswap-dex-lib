package pools

import (
	"fmt"
	"math"

	"github.com/holiman/uint256"

	ekubomath "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/quoting"
)

type (
	MevCapturePoolSwapState = ConcentratedPoolSwapState
	MevCapturePoolState     = ConcentratedPoolState

	MevCapturePool struct {
		*ConcentratedPool
		lastTick         int32
		swappedThisBlock bool
	}
)

func (p *MevCapturePool) CloneSwapStateOnly() Pool {
	cloned := *p
	cloned.ConcentratedPool = p.ConcentratedPool.CloneSwapStateOnly().(*ConcentratedPool)
	return &cloned
}

func (p *MevCapturePool) SetSwapState(state quoting.SwapState) {
	p.ConcentratedPoolSwapState = state.(*MevCapturePoolSwapState)
	p.swappedThisBlock = true
}

func (p *MevCapturePool) Quote(amount *uint256.Int, isToken1 bool) (*quoting.Quote, error) {
	quote, err := p.ConcentratedPool.Quote(amount, isToken1)
	if err != nil {
		return nil, err
	}
	return p.mevCaptureQuote(amount, quote)
}

// mevCaptureQuote is the pool's quote of amount from quote, the concentrated pool's quote of it.
func (p *MevCapturePool) mevCaptureQuote(amount *uint256.Int, quote *quoting.Quote) (*quoting.Quote, error) {
	quote.SwapInfo.Forward = &p.key.Config.Extension

	tickAfterSwap := ekubomath.ApproximateSqrtRatioToTick(quote.SwapInfo.SwapStateAfter.(*ConcentratedPoolSwapState).SqrtRatio)

	poolConfig := &p.key.Config
	approximateFeeMultiplier := math.Abs(float64(tickAfterSwap-p.lastTick)) / float64(poolConfig.TypeConfig.TickSpacing)

	fixedPointAdditionalFee := uint64(min(math.Round(approximateFeeMultiplier*float64(poolConfig.Fee)), math.MaxUint64))

	if !p.swappedThisBlock {
		quote.Gas += quoting.GasCostOfOneMevCaptureStateUpdate
	}

	quote.Gas += quoting.ExtraBaseGasCostOfOneMevCaptureSwap

	if fixedPointAdditionalFee == 0 {
		return quote, nil
	}

	calculatedAmount := quote.CalculatedAmount

	if amount.Sign() >= 0 {
		// exact input, remove the additional fee from the output
		calculatedAmount.Sub(calculatedAmount, ekubomath.ComputeFee(calculatedAmount, fixedPointAdditionalFee))
	} else {
		// exact output, add the additional fee to the output
		inputAmountFee := ekubomath.ComputeFee(calculatedAmount, poolConfig.Fee)
		inputAmount := inputAmountFee.Sub(calculatedAmount, inputAmountFee)

		bf, err := ekubomath.AmountBeforeFee(inputAmount, fixedPointAdditionalFee)
		if err != nil {
			return nil, fmt.Errorf("amount before fee calculation: %w", err)
		}

		calculatedAmount.Add(calculatedAmount, bf.Sub(bf, inputAmount))
	}

	return quote, nil
}

func (p *MevCapturePool) ApplyEvent(event Event, data []byte, blockTimestamp uint64) error {
	if err := p.ConcentratedPool.ApplyEvent(event, data, blockTimestamp); err != nil {
		return err
	}

	if event == EventSwapped {
		p.swappedThisBlock = true
	}

	return nil
}

func (p *MevCapturePool) NewBlock() {
	p.swappedThisBlock = false
	p.lastTick = p.ActiveTick
}

func NewMevCapturePool(key *ConcentratedPoolKey, state *MevCapturePoolState) *MevCapturePool {
	return &MevCapturePool{
		ConcentratedPool: NewConcentratedPool(key, state),
		lastTick:         state.ActiveTick,
		swappedThisBlock: false,
	}
}
