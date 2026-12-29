package tickerdualpool

import (
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Separate fee floors differ from the combined floor by at most one unit.
// GrossBeforeFee(desired-1) is a lower bound. With fees capped at 20%, the
// safe GrossBeforeFee(desired) bound is at most two gross units above it.
func grossBeforeOutputFees(desired *uint256.Int, hook, tax uint64) (*uint256.Int, error) {
	var lowerNet uint256.Int
	lowerNet.SubUint64(desired, 1)
	gross := uniswapv4.GrossBeforeFee(&lowerNet, uint256.NewInt(hook+tax), uint256.NewInt(totalWeightBps))
	if gross.IsZero() {
		gross.SetOne()
	}
	for range 3 {
		_, _, net := outputFees(gross, hook, tax)
		if net.Cmp(desired) >= 0 {
			return gross, nil
		}
		gross.AddUint64(gross, 1)
	}
	return nil, ErrInvalidState
}

// QuoteRequiredInput inverts output fees before pricing temporary liquidity.
// Every probe reuses one allocation; teardown is calculated only for the result.
func QuoteRequiredInput(s State, zeroForOne bool, desired *uint256.Int) (Quote, error) {
	if desired == nil || desired.IsZero() || desired.BitLen() > 127 {
		return Quote{}, ErrInvalidState
	}
	state, err := realizablePool(s)
	if err != nil {
		return Quote{}, err
	}
	hook, tax, err := outputFeeRates(s)
	if err != nil {
		return Quote{}, err
	}
	gross, err := grossBeforeOutputFees(desired, hook, tax)
	if err != nil {
		return Quote{}, err
	}
	prepared, err := prepareTemporaryLiquidity(state, s.TickSpacing, zeroForOne)
	if err != nil {
		return Quote{}, err
	}
	if state.SqrtPriceX96.IsZero() {
		return Quote{}, ErrInvalidQuoteState
	}
	grossQuote := func(input *uint256.Int) (*uint256.Int, error) {
		result, err := prepared.swap(input.Clone()) // MinAmountIn reuses input
		if err != nil {
			return nil, err
		}
		return result.amountOut, nil
	}
	// Reuse DualPool's spot-price guess rather than equating output and input
	// units when the currencies can differ by many orders of magnitude.
	guess := spotGuess(gross, state.SqrtPriceX96, zeroForOne)
	for range 2 {
		if gross.BitLen() > 127 {
			return Quote{}, uniswapv4.ErrAmountOutUnreachable
		}
		input, err := uniswapv4.MinAmountIn(gross, &guess, grossQuote)
		if err != nil {
			return Quote{}, err
		}
		result, err := prepared.swap(input)
		if err != nil {
			return Quote{}, err
		}
		_, _, net := outputFees(result.amountOut, hook, tax)
		if net.Cmp(desired) >= 0 {
			swap, err := prepared.finish(result)
			if err != nil {
				return Quote{}, err
			}
			return quoteWithOutputFees(s, swap)
		}
		// A price step skipped the qualifying gross and hit a one-unit fee dip.
		// Only the middle of the three-unit window can do this; the next gross
		// reaches the safe combined-fee bound. One additional search suffices.
		gross.AddUint64(result.amountOut, 1)
		guess = *input
	}
	return Quote{}, uniswapv4.ErrAmountOutUnreachable
}

var q96 = new(uint256.Int).Lsh(big256.U1, 96)

// spotGuess is ceil(gross / price) with price = (sqrtPriceX96 / 2^96)^2, saturating at the max uint256. It only
// seeds MinAmountIn's search, so the two-step ceil for prices whose square exceeds 256 bits is enough.
func spotGuess(gross, sqrtPriceX96 *uint256.Int, zeroForOne bool) (guess uint256.Int) {
	steps := [][2]*uint256.Int{{q96, sqrtPriceX96}, {q96, sqrtPriceX96}}
	if !zeroForOne {
		steps = [][2]*uint256.Int{{sqrtPriceX96, q96}, {sqrtPriceX96, q96}}
	}
	if sqrtPriceX96.BitLen() <= 128 {
		var price uint256.Int
		price.Mul(sqrtPriceX96, sqrtPriceX96)
		q192 := new(uint256.Int).Lsh(big256.U1, 192)
		steps = [][2]*uint256.Int{{q192, &price}}
		if !zeroForOne {
			steps = [][2]*uint256.Int{{&price, q192}}
		}
	}
	guess.Set(gross)
	for _, step := range steps {
		var rem uint256.Int
		rem.MulMod(&guess, step[0], step[1])
		if _, overflow := guess.MulDivOverflow(&guess, step[0], step[1]); overflow || guess.Eq(big256.UMax) {
			return *big256.UMax
		} else if !rem.IsZero() {
			guess.AddUint64(&guess, 1)
		}
	}
	return guess
}
