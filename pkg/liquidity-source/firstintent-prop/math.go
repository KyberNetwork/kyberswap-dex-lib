package firstintentprop

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// levelPrice is a level's price for token0 times uPriceScale at an age of the price. ok is false
// when the level has moved all the way from mid: neither it nor a level after it is there.
//
// Bounds: mid is a uint128 and the shift is below 1e5, so a price is below 2^146; sizes are below
// 2^144, so every amount computed from the two is below 2^215.
func (e *Extra) levelPrice(in, i int, age int64) (price uint256.Int, ok bool) {
	shift := e.Widen*uint64(age) + e.Markup + e.Levels[in][i].Offset
	if shift >= tenthsOfBp {
		return price, false
	}
	if in == 0 {
		price.SetUint64(tenthsOfBp - shift)
	} else {
		price.SetUint64(tenthsOfBp + shift)
	}
	price.Mul(&price, &e.Mid)
	return price, true
}

// quote is the pair's own walk: the input is consumed best level first and the output of each level
// is rounded for the pair. An input that does not fit in the levels whole is refused.
func (e *Extra) quote(in int, amountIn *uint256.Int, age int64) (amountOut uint256.Int, err error) {
	remaining := *amountIn
	var part uint256.Int
	for i := 0; i < maxLevels && !remaining.IsZero(); i++ {
		price, ok := e.levelPrice(in, i, age)
		if !ok {
			break
		}
		size := &e.Levels[in][i].Size
		if size.IsZero() {
			continue
		}
		if in == 0 {
			sold := big256.Min(&remaining, size)
			amountOut.Add(&amountOut, big256.MulDivDown(&part, sold, &price, uPriceScale))
			remaining.Sub(&remaining, sold)
			continue
		}
		if big256.MulDivUp(&part, size, &price, uPriceScale); !remaining.Lt(&part) {
			amountOut.Add(&amountOut, size)
			remaining.Sub(&remaining, &part)
		} else {
			amountOut.Add(&amountOut, big256.MulDivDown(&part, &remaining, uPriceScale, &price))
			remaining.Clear()
		}
	}
	if !remaining.IsZero() {
		return amountOut, ErrAboveTakeable
	}
	return amountOut, nil
}

// quoteIn is the smallest input whose quote is at least amountOut, or, when the levels give less,
// all that they take.
func (e *Extra) quoteIn(in int, amountOut *uint256.Int, age int64) (amountIn uint256.Int) {
	remaining := *amountOut
	var levelIn, levelOut uint256.Int
	for i := 0; i < maxLevels && !remaining.IsZero(); i++ {
		price, ok := e.levelPrice(in, i, age)
		if !ok {
			break
		}
		size := &e.Levels[in][i].Size
		if in == 0 {
			levelIn = *size
			big256.MulDivDown(&levelOut, size, &price, uPriceScale)
		} else {
			big256.MulDivUp(&levelIn, size, &price, uPriceScale)
			levelOut = *size
		}
		if remaining.Gt(&levelOut) {
			remaining.Sub(&remaining, &levelOut)
		} else {
			if in == 0 {
				big256.MulDivUp(&levelIn, &remaining, uPriceScale, &price)
			} else {
				big256.MulDivUp(&levelIn, &remaining, &price, uPriceScale)
			}
			remaining.Clear()
		}
		amountIn.Add(&amountIn, &levelIn)
	}
	return amountIn
}

// take removes amount of token0 from a side, best level first.
func (e *Extra) take(in int, amount *uint256.Int) {
	remaining := *amount
	for i := range e.Levels[in] {
		size := &e.Levels[in][i].Size
		taken := *big256.Min(&remaining, size)
		size.Sub(size, &taken)
		remaining.Sub(&remaining, &taken)
	}
}
