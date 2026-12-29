package saddle

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// big.Int views of the math, for tests that hold big.Int values.
var (
	FeeDenominator = bignumber.NewBig10("10000000000")
	APrecision     = big.NewInt(100)
)

func toU256(dst *uint256.Int, src *big.Int) error {
	if src == nil || src.Sign() < 0 || dst.SetFromBig(src) {
		return errInvalidAmount
	}
	return nil
}

func toU256s(src []*big.Int) ([]uint256.Int, error) {
	dst := make([]uint256.Int, len(src))
	for i := range src {
		if err := toU256(&dst[i], src[i]); err != nil {
			return nil, err
		}
	}
	return dst, nil
}

type bigParams struct {
	balances, multipliers []uint256.Int
	a                     uint256.Int
}

func newBigParams(balances, tokenPrecisionMultipliers []*big.Int, futureATime int64, futureA *big.Int,
	initialATime int64, initialA *big.Int) (*bigParams, error) {
	var p bigParams
	var err error
	if p.balances, err = toU256s(balances); err != nil {
		return nil, err
	}
	if p.multipliers, err = toU256s(tokenPrecisionMultipliers); err != nil {
		return nil, err
	}
	var fA, iA uint256.Int
	if err = toU256(&fA, futureA); err != nil {
		return nil, err
	}
	if err = toU256(&iA, initialA); err != nil {
		return nil, err
	}
	p.a, err = getAPrecise(futureATime, &fA, initialATime, &iA)
	return &p, err
}

// CalculateSwap returns the output of dx of token tokenIndexFrom in token tokenIndexTo, and the fee at
// the pool's precision.
func CalculateSwap(
	balances []*big.Int,
	tokenPrecisionMultipliers []*big.Int,
	futureATime int64,
	futureA *big.Int,
	initialATime int64,
	initialA *big.Int,
	swapFee *big.Int,
	tokenIndexFrom int,
	tokenIndexTo int,
	dx *big.Int,
) (*big.Int, *big.Int, error) {
	p, err := newBigParams(balances, tokenPrecisionMultipliers, futureATime, futureA, initialATime, initialA)
	if err != nil {
		return nil, nil, err
	}
	var fee, amount, dy, dyFee uint256.Int
	if err := toU256(&fee, swapFee); err != nil {
		return nil, nil, err
	}
	if err := toU256(&amount, dx); err != nil {
		return nil, nil, err
	}
	if err := calculateSwap(p.balances, p.multipliers, &p.a, &fee, tokenIndexFrom, tokenIndexTo, &amount, &dy,
		&dyFee); err != nil {
		return nil, nil, err
	}
	return dy.ToBig(), dyFee.ToBig(), nil
}

// CalculateRemoveLiquidityOneToken returns the amount of token tokenIndex that withdrawing tokenAmount
// of the LP token gives, and the swap fee.
func CalculateRemoveLiquidityOneToken(
	balances []*big.Int,
	tokenPrecisionMultipliers []*big.Int,
	futureATime int64,
	futureA *big.Int,
	initialATime int64,
	initialA *big.Int,
	swapFee *big.Int,
	withdrawFee *big.Int,
	lpSupply *big.Int,
	tokenIndex int,
	tokenAmount *big.Int,
) (*big.Int, *big.Int, error) {
	p, err := newBigParams(balances, tokenPrecisionMultipliers, futureATime, futureA, initialATime, initialA)
	if err != nil {
		return nil, nil, err
	}
	var fee, wFee, supply, amount, dy, dySwapFee uint256.Int
	for _, v := range []struct {
		dst *uint256.Int
		src *big.Int
	}{{&fee, swapFee}, {&wFee, withdrawFee}, {&supply, lpSupply}, {&amount, tokenAmount}} {
		if err := toU256(v.dst, v.src); err != nil {
			return nil, nil, err
		}
	}
	if err := calculateWithdrawOneToken(p.balances, p.multipliers, &p.a, &fee, &wFee, &supply, tokenIndex, &amount,
		&dy, &dySwapFee); err != nil {
		return nil, nil, err
	}
	return dy.ToBig(), dySwapFee.ToBig(), nil
}

// CalculateAddLiquidityOneToken returns the LP tokens that depositing tokenAmount of token tokenIndex
// mints, and a zero fee.
func CalculateAddLiquidityOneToken(
	balances []*big.Int,
	tokenPrecisionMultipliers []*big.Int,
	futureATime int64,
	futureA *big.Int,
	initialATime int64,
	initialA *big.Int,
	withdrawFee *big.Int,
	lpSupply *big.Int,
	tokenIndex int,
	tokenAmount *big.Int,
) (*big.Int, *big.Int, error) {
	p, err := newBigParams(balances, tokenPrecisionMultipliers, futureATime, futureA, initialATime, initialA)
	if err != nil {
		return nil, nil, err
	}
	if tokenIndex < 0 || tokenIndex >= len(p.balances) {
		return nil, nil, errTokenIndexOutOfRange
	}
	var wFee, supply, out uint256.Int
	if err := toU256(&wFee, withdrawFee); err != nil {
		return nil, nil, err
	}
	if err := toU256(&supply, lpSupply); err != nil {
		return nil, nil, err
	}
	amounts := make([]uint256.Int, len(p.balances))
	if err := toU256(&amounts[tokenIndex], tokenAmount); err != nil {
		return nil, nil, err
	}
	if err := calculateTokenAmount(p.balances, p.multipliers, &p.a, &wFee, &supply, amounts, true, &out); err != nil {
		return nil, nil, err
	}
	return out.ToBig(), new(big.Int), nil
}

// GetDyUnderlying returns the output of dx of token tokenIndexFrom in token tokenIndexTo after the
// dynamic (off-peg) fee, and that fee.
func GetDyUnderlying(
	balances []*big.Int,
	tokenPrecisionMultipliers []*big.Int,
	futureATime int64,
	futureA *big.Int,
	initialATime int64,
	initialA *big.Int,
	swapFee *big.Int,
	offPegFeeMultiplier *big.Int,
	tokenIndexFrom int,
	tokenIndexTo int,
	dx *big.Int,
) (*big.Int, *big.Int, error) {
	p, err := newBigParams(balances, tokenPrecisionMultipliers, futureATime, futureA, initialATime, initialA)
	if err != nil {
		return nil, nil, err
	}
	var fee, feeMul, amount, dy, dyFee uint256.Int
	for _, v := range []struct {
		dst *uint256.Int
		src *big.Int
	}{{&fee, swapFee}, {&feeMul, offPegFeeMultiplier}, {&amount, dx}} {
		if err := toU256(v.dst, v.src); err != nil {
			return nil, nil, err
		}
	}
	if err := getDyUnderlying(p.balances, p.multipliers, &p.a, &fee, &feeMul, tokenIndexFrom, tokenIndexTo, &amount,
		&dy, &dyFee); err != nil {
		return nil, nil, err
	}
	return dy.ToBig(), dyFee.ToBig(), nil
}
