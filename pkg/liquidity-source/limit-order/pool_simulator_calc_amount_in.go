package limitorder

import (
	"fmt"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const basisPoint = 10000

// CalcAmtIn returns the smallest amountIn that fills at least TokenAmountOut, quoted as CalcAmtOut quotes it.
func (p *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	amountOut := params.TokenAmountOut.Amount
	if amountOut.IsZero() {
		return nil, ErrCannotFulfillAmountOut
	}
	tokenIn, tokenOut := params.TokenIn, params.TokenAmountOut.Token
	amountIn, err := p.calcMinAmountIn(p.getSwapSide(tokenIn, tokenOut), &amountOut, params.Limit)
	if err != nil {
		return nil, err
	}

	// Run the exact-in path so SwapInfo and fallback orders match CalcAmtOut(amountIn).
	res, err := p.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: tokenIn, Amount: amountIn}, TokenOut: tokenOut, Limit: params.Limit})
	if err != nil {
		return nil, err
	} else if res.TokenAmountOut.Amount.Lt(&amountOut) {
		return nil, ErrCannotFulfillAmountOut
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: amountIn},
		Gas:           res.Gas,
		SwapInfo:      res.SwapInfo,
	}, nil
}

// calcMinAmountIn inverts calcAmountOutWithSwapInfo: it returns the minimum amountIn that yields at least amountOut.
// Exact-in fully fills an order only when takingAmountAfterFee(remaining amountIn) > remainingTakingAmount,
// then partially fills a later order. So amountIn at a fully filled order i is
// max(fullCost_i + amountIn_{i+1}, minFullFillAmountIn_i).
func (p *PoolSimulator) calcMinAmountIn(swapSide SwapSide, amountOut *uint256.Int,
	limit pool.SwapLimit) (uint256.Int, error) {
	orderIDs := p.getOrderIDsBySwapSide(swapSide)
	if limit != nil {
		orderIDs = p.filterOrdersByAllowedSenders(orderIDs, limit.GetAllowedSenders())
	}

	type fullFill struct {
		cost, minAmountIn uint256.Int
	}
	var fullFills []fullFill
	usedByMaker := make(map[string]uint256.Int, len(p.allMakersBalanceAllowance))

	var need, ownMaking, remainingMaking, remainingTaking, filledMaking, filledTaking, makerFee, makerFeeDenom, takerFeeNum,
		amountIn uint256.Int
	var terms orderTerms
	need.Set(amountOut)
	found := false
	for _, orderID := range orderIDs {
		order, ok := p.ordersMapping[orderID]
		if !ok {
			return uint256.Int{}, fmt.Errorf("order %d is not existed in pool", orderID)
		}

		if !order.remainingAmount(&terms, &ownMaking, &remainingMaking, &remainingTaking, limit, usedByMaker) {
			continue
		}
		makerFeePct, takerFeePct := terms.feePcts()
		makerFeeDenom.SetUint64(basisPoint - makerFeePct)
		takerFeeNum.SetUint64(basisPoint + takerFeePct)

		// min filledMaking with filledMaking - ceil(filledMaking*makerFee/BPS) >= need; exact-in skips 0-making fills
		big256.MulDivUp(&filledMaking, &need, big256.UBasisPoint, &makerFeeDenom)
		if filledMaking.IsZero() {
			filledMaking.SetOne()
		}
		// min filledTaking with floor(filledTaking*making/taking) >= filledMaking
		big256.MulDivUp(&filledTaking, &filledMaking, &terms.taking, &terms.making)
		if !filledTaking.Gt(&remainingTaking) {
			// min amountIn with floor(amountIn*BPS/(BPS+takerFee)) >= filledTaking
			big256.MulDivUp(&amountIn, &filledTaking, &takerFeeNum, big256.UBasisPoint)
			found = true
			break
		}

		// fully fill this order as fillOrder does: remainingTaking buys floor(remainingTaking*making/taking)
		big256.MulDivDown(&filledMaking, &remainingTaking, &terms.making, &terms.taking)
		if filledMaking.IsZero() {
			continue // exact-in skips an order that gives no maker wei
		}
		var f fullFill
		terms.amountWithTakerFee(&f.cost, &remainingTaking)
		// min amountIn with floor(amountIn*BPS/(BPS+takerFee)) > remainingTaking
		f.minAmountIn.AddUint64(&remainingTaking, 1)
		big256.MulDivUp(&f.minAmountIn, &f.minAmountIn, &takerFeeNum, big256.UBasisPoint)
		fullFills = append(fullFills, f)

		// as CalcAmountOut does: the order's whole capped making, not just its fill
		addUsedMaking(usedByMaker, order.Maker, &remainingMaking)
		filledMaking.Sub(&filledMaking, terms.makerFee(&makerFee, &filledMaking))
		if need.Gt(&filledMaking) {
			need.Sub(&need, &filledMaking)
		} else {
			need.Clear()
		}
	}
	if !found {
		return uint256.Int{}, ErrCannotFulfillAmountOut
	}

	for i := len(fullFills) - 1; i >= 0; i-- {
		if amountIn.Add(&amountIn, &fullFills[i].cost); amountIn.Lt(&fullFills[i].minAmountIn) {
			amountIn.Set(&fullFills[i].minAmountIn)
		}
	}
	return amountIn, nil
}
