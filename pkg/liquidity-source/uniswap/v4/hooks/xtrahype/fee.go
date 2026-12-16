package xtrahype

import (
	"math/big"

	"github.com/holiman/uint256"
)

var q96 = new(big.Int).Lsh(big.NewInt(1), 96)

// priceGap mirrors XtraHook.priceGap: how far (pips) the pool's price is from the reference, and whether it is above,
// from the pool's sqrtPriceX96 and the reference's answer for probe0 of currency0 (refOut, 0 = no answer).
func priceGap(probe0, sqrtPriceX96, refOut *big.Int) (gap uint32, poolAbove bool) {
	if refOut == nil || refOut.Sign() == 0 {
		return noReference, true
	}
	poolOut := new(big.Int).Mul(probe0, sqrtPriceX96)
	poolOut.Quo(poolOut, q96)
	poolOut.Mul(poolOut, sqrtPriceX96)
	poolOut.Quo(poolOut, q96)
	poolAbove = poolOut.Cmp(refOut) > 0
	diff := new(big.Int).Sub(poolOut, refOut)
	diff.Abs(diff)
	diff.Mul(diff, big.NewInt(pips))
	diff.Quo(diff, refOut)
	if !diff.IsUint64() || diff.Uint64() > noReference {
		return noReference, poolAbove
	}
	return uint32(diff.Uint64()), poolAbove
}

// currentFee mirrors XtraHook.getCurrentFee for a sender that is not fee-exempt: the largest of the base fee, the
// size fee once the specified amount reaches the threshold of the currency it is in, and the drift fee (gap plus
// margin) when the swap moves the pool toward the reference; the maximum fee with no reference; capped at maxFee.
// specified is the swap's specified amount (input for exact-in), specifies0 whether it is in currency0.
func (c *Config) currentFee(zeroForOne bool, specified *big.Int, specifies0 bool, sqrtPriceX96, refOut *big.Int) uint32 {
	fee := c.BaseFee
	threshold := c.SizeThreshold1
	if specifies0 {
		threshold = c.SizeThreshold0
	}
	if threshold != nil && threshold.Sign() != 0 && specified.Cmp(threshold.ToBig()) >= 0 && c.SizeFee > fee {
		fee = c.SizeFee
	}
	if c.HasOracle {
		gap, poolAbove := priceGap(c.Probe0.ToBig(), sqrtPriceX96, refOut)
		if gap == noReference {
			fee = c.MaxFee
		} else if gap > c.DriftTolerance && poolAbove == zeroForOne {
			if d := gap + c.DriftMargin; d > fee {
				fee = min(d, noReference)
			}
		}
	}
	return min(fee, c.MaxFee)
}

// Config is XtraHook.pools(id): a pool's fee settings.
type Config struct {
	BaseFee        uint32       `json:"b"`
	SizeFee        uint32       `json:"s,omitempty"`
	MaxFee         uint32       `json:"m"`
	DriftTolerance uint32       `json:"dt,omitempty"`
	DriftMargin    uint32       `json:"dm,omitempty"`
	SizeThreshold0 *uint256.Int `json:"t0,omitempty"`
	SizeThreshold1 *uint256.Int `json:"t1,omitempty"`
	HasOracle      bool         `json:"o,omitempty"`
	Probe0         *uint256.Int `json:"p,omitempty"`
}
