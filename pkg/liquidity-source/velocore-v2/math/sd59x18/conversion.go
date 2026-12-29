package sd59x18

import "github.com/holiman/uint256"

func ConvertSD59x18(x *uint256.Int) (*SD59x18, error) {
	if x.Slt(uMIN_CONVERT) {
		return nil, Err_PRBMath_SD59x18_Convert_Underflow
	}

	if x.Sgt(uMAX_CONVERT) {
		return nil, Err_PRBMath_SD59x18_Convert_Overflow
	}

	z := new(SD59x18)
	z.value.Mul(x, uUNIT)

	return z, nil
}

func ConvertBI(x *SD59x18) *uint256.Int {
	return new(uint256.Int).SDiv(&x.value, uUNIT)
}
