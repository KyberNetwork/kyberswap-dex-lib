package liquiditybookv20

import "github.com/holiman/uint256"

type Bin struct {
	ID       uint32       `json:"id"`
	ReserveX *uint256.Int `json:"reserveX"`
	ReserveY *uint256.Int `json:"reserveY"`
}

func (b *Bin) isEmptyForSwap(swapForX bool) bool {
	if swapForX {
		return b.ReserveX.IsZero()
	}
	return b.ReserveY.IsZero()
}

func (b *Bin) isEmpty() bool {
	return b.ReserveX.IsZero() && b.ReserveY.IsZero()
}

func (b *Bin) getReserveOut(swapForX bool) *uint256.Int {
	if swapForX {
		return b.ReserveX
	}
	return b.ReserveY
}

func (b *Bin) getAmounts(
	fp *feeParameters,
	activeID uint32,
	swapForY bool,
	amountIn *uint256.Int,
) (*uint256.Int, *uint256.Int, *uint256.Int, *uint256.Int, error) {
	price, err := getPriceFromID(activeID, fp.BinStep)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	binReserveOut := b.getReserveOut(!swapForY)
	amountInToBin, amountOutOfBin := new(uint256.Int), binReserveOut
	if swapForY {
		err = shiftDivRoundUp(amountInToBin, binReserveOut, scaleOffset, price)
	} else {
		err = mulShiftRoundUp(amountInToBin, binReserveOut, price, scaleOffset)
	}
	if err != nil {
		return nil, nil, nil, nil, err
	}

	fp.updateVolatilityAccumulated(activeID)

	fee, err := fp.getFeeAmount(amountInToBin)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	totalFee, protocolFee := fp.getFeeAmountDistribution(fee)

	var maxAmountIn uint256.Int
	if maxAmountIn.Add(amountInToBin, totalFee).Cmp(amountIn) > 0 {
		totalFee, protocolFee = fp.getFeeAmountDistribution(fp.getFeeAmountFrom(amountIn))
		amountInToBin.Sub(amountIn, totalFee)

		amountOutOfBin = new(uint256.Int)
		if swapForY {
			err = mulShiftRoundDown(amountOutOfBin, amountInToBin, price, scaleOffset)
		} else {
			err = shiftDivRoundDown(amountOutOfBin, amountInToBin, scaleOffset, price)
		}
		if err != nil {
			return nil, nil, nil, nil, err
		}

		if amountOutOfBin.Cmp(binReserveOut) > 0 {
			amountOutOfBin = binReserveOut
		}
	}

	return amountInToBin, amountOutOfBin, totalFee, protocolFee, nil
}

type binReserveChanges struct {
	BinID      uint32      `json:"binId"`
	AmountXIn  uint256.Int `json:"amountInX"`
	AmountXOut uint256.Int `json:"amountOutX"`
	AmountYIn  uint256.Int `json:"amountInY"`
	AmountYOut uint256.Int `json:"amountOutY"`
}

func newBinReserveChanges(
	binID uint32,
	swapForX bool,
	amountIn *uint256.Int,
	amountOut *uint256.Int,
) binReserveChanges {
	if swapForX {
		return binReserveChanges{BinID: binID, AmountXOut: *amountOut, AmountYIn: *amountIn}
	}
	return binReserveChanges{BinID: binID, AmountXIn: *amountIn, AmountYOut: *amountOut}
}
