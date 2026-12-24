package liquiditybookv20

import (
	"math"

	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type feeParameters struct {
	BinStep                  uint16 `json:"binStep"`
	BaseFactor               uint16 `json:"baseFactor"`
	FilterPeriod             uint16 `json:"filterPeriod"`
	DecayPeriod              uint16 `json:"decayPeriod"`
	ReductionFactor          uint16 `json:"reductionFactor"`
	VariableFeeControl       uint32 `json:"variableFeeControl"`
	ProtocolShare            uint16 `json:"protocolShare"`
	MaxVolatilityAccumulated uint32 `json:"maxVolatilityAccumulated"`
	VolatilityAccumulated    uint32 `json:"volatilityAccumulated"`
	VolatilityReference      uint32 `json:"volatilityReference"`
	IndexRef                 uint32 `json:"indexRef"`
	Time                     uint64 `json:"time"`
}

func (fp *feeParameters) updateVariableFeeParameters(blockTimestamp uint64, activeID uint32) {
	delta := blockTimestamp - fp.Time

	if delta >= uint64(fp.FilterPeriod) || fp.Time == 0 {
		fp.IndexRef = activeID
		if delta < uint64(fp.DecayPeriod) {
			fp.VolatilityReference = uint32(uint64(fp.ReductionFactor) * uint64(fp.VolatilityAccumulated) / basisPointMax)
		} else {
			fp.VolatilityReference = 0
		}
	}

	fp.Time = blockTimestamp

	fp.updateVolatilityAccumulated(activeID)
}

func (fp *feeParameters) updateVolatilityAccumulated(activeID uint32) {
	absSub := math.Abs(float64(activeID) - float64(fp.IndexRef))
	volatilityAccumulated := min(uint64(absSub)*basisPointMax+uint64(fp.VolatilityReference), uint64(fp.MaxVolatilityAccumulated))

	fp.VolatilityAccumulated = uint32(volatilityAccumulated)
}

func (fp *feeParameters) getFeeAmount(amount *uint256.Int) (*uint256.Int, error) {
	fee := fp.getTotalFee()
	if !fee.Lt(precison) {
		return nil, ErrFeeTooLarge
	}
	var denominator uint256.Int
	denominator.Sub(precison, fee)
	return big256.MulDivUp(new(uint256.Int), amount, fee, &denominator), nil
}

// getFeeAmountFrom is the fee within amountWithFees, rounded up, as the pair's FeeHelper takes it when
// a swap ends inside a bin: the fee rate times the whole amount, not the amount net of the fee.
func (fp *feeParameters) getFeeAmountFrom(amountWithFees *uint256.Int) *uint256.Int {
	return big256.MulDivUp(new(uint256.Int), amountWithFees, fp.getTotalFee(), precison)
}

func (fp *feeParameters) getTotalFee() *uint256.Int {
	var baseFee, variableFee uint256.Int
	fp.getBaseFee(&baseFee)
	fp.getVariableFee(&variableFee)
	return new(uint256.Int).Add(&baseFee, &variableFee)
}

func (fp *feeParameters) getBaseFee(baseFee *uint256.Int) *uint256.Int {
	baseFee.SetUint64(uint64(fp.BaseFactor) * uint64(fp.BinStep))
	return baseFee.Mul(baseFee, big256.TenPow(10)) // 1e10
}

func (fp *feeParameters) getVariableFee(variableFee *uint256.Int) *uint256.Int {
	if fp.VariableFeeControl == 0 {
		return variableFee.Clear()
	}

	var prod, tmp uint256.Int
	prod.SetUint64(uint64(fp.VolatilityAccumulated) * uint64(fp.BinStep))
	variableFee.Mul(variableFee.Mul(&prod, &prod), tmp.SetUint64(uint64(fp.VariableFeeControl)))
	return variableFee.Div(variableFee.AddUint64(variableFee, 99), big256.TenPow(2)) // 100
}

func (fp *feeParameters) getFeeAmountDistribution(fees *uint256.Int) (*uint256.Int, *uint256.Int) {
	protocol := new(uint256.Int).SetUint64(uint64(fp.ProtocolShare))
	protocol.Div(protocol.Mul(fees, protocol), uBasisPointMax)
	return fees, protocol
}
