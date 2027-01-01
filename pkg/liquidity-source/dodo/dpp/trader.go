package dpp

import (
	"fmt"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
)

// https://github.com/DODOEX/contractV2/blob/c58c067c4038437610a9cc8aef8f8025e2af4f63/contracts/DODOPrivatePool/impl/DPPTrader.sol#L201
//
// It also returns the R state after the swap and the target the contract stores with it when R changes
// (state.B0, adjusted; nil when R stays).
func (p *PoolSimulator) querySellBase(payBaseAmount *uint256.Int) (
	receiveQuoteAmount *uint256.Int,
	lpFee *uint256.Int,
	mtFee *uint256.Int,
	newR libv2.RState,
	newTarget *uint256.Int,
	err error,
) {
	defer func() {
		if r := recover(); r != nil {
			if recoveredError, ok := r.(error); ok {
				err = recoveredError
			} else {
				err = fmt.Errorf("unexpected panic: %v", r)
			}
		}
	}()

	state := p.getPMMState()
	receiveQuoteAmount, newR = libv2.SellBaseToken(state, payBaseAmount)
	if newR != state.R {
		// the contract stores the target only when R changes; a copy, so the result shares no pointer with the state
		newTarget = new(uint256.Int).Set(state.B0)
	}
	lpFee = libv2.DecimalMathMulFloor(receiveQuoteAmount, p.LpFeeRate)
	mtFee = libv2.DecimalMathMulFloor(receiveQuoteAmount, p.MtFeeRate)
	receiveQuoteAmount = libv2.SafeSub(
		libv2.SafeSub(
			receiveQuoteAmount,
			lpFee,
		),
		mtFee,
	)

	return
}

// https://github.com/DODOEX/contractV2/blob/c58c067c4038437610a9cc8aef8f8025e2af4f63/contracts/DODOPrivatePool/impl/DPPTrader.sol#L223
//
// It also returns the R state after the swap and the target the contract stores with it when R changes
// (state.Q0, adjusted; nil when R stays).
func (p *PoolSimulator) querySellQuote(payQuoteAmount *uint256.Int) (
	receiveBaseAmount *uint256.Int,
	lpFee *uint256.Int,
	mtFee *uint256.Int,
	newR libv2.RState,
	newTarget *uint256.Int,
	err error,
) {
	defer func() {
		if r := recover(); r != nil {
			if recoveredError, ok := r.(error); ok {
				err = recoveredError
			} else {
				err = fmt.Errorf("unexpected panic: %v", r)
			}
		}
	}()

	state := p.getPMMState()
	receiveBaseAmount, newR = libv2.SellQuoteToken(state, payQuoteAmount)
	if newR != state.R {
		// the contract stores the target only when R changes; a copy, so the result shares no pointer with the state
		newTarget = new(uint256.Int).Set(state.Q0)
	}
	lpFee = libv2.DecimalMathMulFloor(receiveBaseAmount, p.LpFeeRate)
	mtFee = libv2.DecimalMathMulFloor(receiveBaseAmount, p.MtFeeRate)
	receiveBaseAmount = libv2.SafeSub(
		libv2.SafeSub(
			receiveBaseAmount,
			lpFee,
		),
		mtFee,
	)

	return
}
