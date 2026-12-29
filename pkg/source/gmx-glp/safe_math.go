package gmxglp

import "github.com/holiman/uint256"

func mul(a, b *uint256.Int) (*uint256.Int, error) {
	c, overflow := new(uint256.Int).MulOverflow(a, b)
	if overflow {
		return nil, ErrSafeMathMulOverflow
	}

	return c, nil
}

func div(a, b *uint256.Int) (*uint256.Int, error) {
	if b.IsZero() {
		return nil, ErrSafeMathDivZero
	}

	return new(uint256.Int).Div(a, b), nil
}

func sub(a, b *uint256.Int) (*uint256.Int, error) {
	if b.Gt(a) {
		return nil, ErrSafeMathSubOverflow
	}

	return new(uint256.Int).Sub(a, b), nil
}
