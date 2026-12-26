package math

import (
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
)

var Math *math

type math struct{}

func init() {
	Math = &math{}
}

// https://github.com/balancer/balancer-v2-monorepo/blob/c7d4abbea39834e7778f9ff7999aaceb4e8aa048/pkg/solidity-utils/contracts/math/Math.sol#L83
func (m *math) Mul(a *uint256.Int, b *uint256.Int) (*uint256.Int, error) {
	c, overflow := new(uint256.Int).MulOverflow(a, b)
	if overflow { // the contract's check: c / a != b
		return nil, ErrMulOverflow
	}

	return c, nil
}

// https://github.com/balancer/balancer-v2-monorepo/blob/c7d4abbea39834e7778f9ff7999aaceb4e8aa048/pkg/solidity-utils/contracts/math/Math.sol#L97
func (m *math) DivDown(a *uint256.Int, b *uint256.Int) (*uint256.Int, error) {
	if b.IsZero() {
		return nil, ErrZeroDivision
	}

	return new(uint256.Int).Div(a, b), nil
}

// https://github.com/balancer/balancer-v2-monorepo/blob/master/pkg/solidity-utils/contracts/math/Math.sol#L102
func (m *math) DivUp(a *uint256.Int, b *uint256.Int) (*uint256.Int, error) {
	if b.IsZero() {
		return nil, ErrZeroDivision
	}

	if a.IsZero() {
		return number.Zero, nil
	}

	c := new(uint256.Int).Add(
		number.Number_1,
		new(uint256.Int).Div(
			new(uint256.Int).Sub(a, number.Number_1),
			b,
		),
	)

	return c, nil
}

// https://github.com/balancer/balancer-v2-monorepo/blob/master/pkg/solidity-utils/contracts/math/Math.sol#L89
func (m *math) Div(a *uint256.Int, b *uint256.Int, roundUp bool) (*uint256.Int, error) {
	if roundUp {
		return m.DivUp(a, b)
	}
	return m.DivDown(a, b)
}

func (m *math) DivUpInto(z, a, b *uint256.Int) error {
	if b.IsZero() {
		return ErrZeroDivision
	}
	if a.IsZero() {
		z.Clear()
		return nil
	}

	var tmp uint256.Int
	tmp.SubUint64(a, 1)
	z.Div(&tmp, b)
	z.AddUint64(z, 1)

	return nil
}

func (m *math) Min(a *uint256.Int, b *uint256.Int) *uint256.Int {
	if a.Lt(b) {
		return a
	}
	return b
}

func (m *math) Max(a *uint256.Int, b *uint256.Int) *uint256.Int {
	if a.Gt(b) {
		return a
	}
	return b
}
