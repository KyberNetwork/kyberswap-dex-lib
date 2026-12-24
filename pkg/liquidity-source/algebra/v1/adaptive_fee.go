package algebrav1

import (
	"github.com/holiman/uint256"
)

// port https://github.com/cryptoalgebra/AlgebraV1/blob/dfebf532a27803dafcbf2ba49724740bd6220505/src/core/contracts/libraries/AdaptiveFee.sol

// / @notice Calculates fee based on formula:
// / baseFee + sigmoidVolume(sigmoid1(volatility, volumePerLiquidity) + sigmoid2(volatility, volumePerLiquidity))
// / maximum value capped by baseFee + alpha1 + alpha2
func getFee(
	volatility *uint256.Int,
	volumePerLiquidity *uint256.Int,
	config *FeeConfiguration,
) uint16 {
	sumOfSigmoids := sigmoid(volatility, config.Gamma1, config.Alpha1, uint64(config.Beta1)) +
		sigmoid(volatility, config.Gamma2, config.Alpha2, uint64(config.Beta2))

	// safe since alpha1 + alpha2 + baseFee _must_ be <= type(uint16).max
	return config.BaseFee +
		sigmoid(volumePerLiquidity, config.VolumeGamma, sumOfSigmoids, uint64(config.VolumeBeta))
}

// / @notice calculates α / (1 + e^( (β-x) / γ))
// / that is a sigmoid with a maximum value of α, x-shifted by β, and stretched by γ
// / @dev returns uint256 for fuzzy testing. Guaranteed that the result is not greater than alpha
func sigmoid(
	x *uint256.Int,
	g uint16,
	alpha uint16,
	beta uint64,
) (res uint16) {
	var alphaU, _6g, g8, betaU, diff, num, den uint256.Int
	alphaU.SetUint64(uint64(alpha))
	_6g.SetUint64(6 * uint64(g))
	g8.SetUint64(uint64(g))
	g8.Mul(&g8, &g8)
	g8.Mul(&g8, &g8)
	g8.Mul(&g8, &g8) // g**8 < 128 bits
	betaU.SetUint64(beta)
	if x.Gt(&betaU) {
		diff.Sub(x, &betaU)
		if !diff.Lt(&_6g) {
			return alpha // so x < 19 bits
		}
		// < 128 bits (8*16)
		ex := exp(&diff, g, &g8) // < 155 bits
		num.Mul(&alphaU, ex)
		den.Add(&g8, ex) // in worst case: (16 + 155 bits) / 155 bits
		// so res <= alpha
		res = uint16(num.Div(&num, &den).Uint64())
	} else {
		diff.Sub(&betaU, x)
		if !diff.Lt(&_6g) {
			return 0 // so x < 19 bits
		}
		// < 128 bits (8*16)
		den.Add(&g8, exp(&diff, g, &g8)) // < 156 bits
		num.Mul(&alphaU, &g8)            // in worst case: (16 + 128 bits) / 156 bits
		// g8 <= ex, so res <= alpha
		res = uint16(num.Div(&num, &den).Uint64())
	}
	return
}

// / @notice calculates e^(x/g) * g^8 in a series, since (around zero):
// / e^x = 1 + x + x^2/2 + ... + x^n/n! + ...
// / e^(x/g) = 1 + x/g + x^2/(2*g^2) + ... + x^(n)/(g^n * n!) + ...
func exp(
	x *uint256.Int,
	_g uint16,
	gHighestDegree *uint256.Int,
) *uint256.Int {
	// calculating:
	// g**8 + x * g**7 + (x**2 * g**6) / 2 + (x**3 * g**5) / 6 + (x**4 * g**4) / 24 + (x**5 * g**3) / 120 + (x**6 * g^2) / 720 + x**7 * g / 5040 + x**8 / 40320

	// x**8 < 152 bits (19*8) and g**8 < 128 bits (8*16)
	// so each summand < 152 bits and res < 155 bits
	var g, gDeg, xDeg, term, res, div uint256.Int
	g.SetUint64(uint64(_g))
	res.Set(gHighestDegree) // g**8
	gDeg.Set(gHighestDegree)
	xDeg.Set(x)

	gDeg.Div(&gDeg, &g) // g**7
	res.Add(&res, term.Mul(&xDeg, &gDeg))

	for _, factorial := range [...]uint64{2, 6, 24, 120, 720} { // g**6 ... g**2 with x**2 ... x**6
		gDeg.Div(&gDeg, &g)
		xDeg.Mul(&xDeg, x)
		res.Add(&res, term.Div(term.Mul(&xDeg, &gDeg), div.SetUint64(factorial)))
	}

	xDeg.Mul(&xDeg, x) // x**7
	res.Add(&res, term.Div(term.Mul(&xDeg, &g), div.SetUint64(5040)))
	res.Add(&res, term.Div(term.Mul(&xDeg, x), div.SetUint64(40320)))
	return &res
}
