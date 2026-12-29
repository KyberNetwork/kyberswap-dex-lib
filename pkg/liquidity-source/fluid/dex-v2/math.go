package dexv2

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

func _calculateVars(dexVariables2, token0ExchangePricesAndConfig, token1ExchangePricesAndConfig *uint256.Int, snapshotTimestamp uint64) (CalculatedVars, error) {
	// NOTE: Should not mutate CalculatedVars's fields (readonly)
	decimals := bitField(dexVariables2, BITS_DEX_V2_VARIABLES2_TOKEN_0_DECIMALS, 4)
	if decimals == 15 {
		decimals = 18
	}

	token0NumeratorPrecision, token0DenominatorPrecision := _calculateNumeratorAndDenominatorPrecisions(int64(decimals))

	decimals = bitField(dexVariables2, BITS_DEX_V2_VARIABLES2_TOKEN_1_DECIMALS, 4)
	if decimals == 15 {
		decimals = 18
	}
	token1NumeratorPrecision, token1DenominatorPrecision := _calculateNumeratorAndDenominatorPrecisions(int64(decimals))

	token0SupplyExchangePrice, token0BorrowExchangePrice, err := _calcExchangePrice(token0ExchangePricesAndConfig, snapshotTimestamp)
	if err != nil {
		return CalculatedVars{}, err
	}
	token1SupplyExchangePrice, token1BorrowExchangePrice, err := _calcExchangePrice(token1ExchangePricesAndConfig, snapshotTimestamp)
	if err != nil {
		return CalculatedVars{}, err
	}

	return CalculatedVars{
		Token0NumeratorPrecision:   token0NumeratorPrecision,
		Token0DenominatorPrecision: token0DenominatorPrecision,
		Token1NumeratorPrecision:   token1NumeratorPrecision,
		Token1DenominatorPrecision: token1DenominatorPrecision,

		Token0SupplyExchangePrice: token0SupplyExchangePrice,
		Token0BorrowExchangePrice: token0BorrowExchangePrice,
		Token1SupplyExchangePrice: token1SupplyExchangePrice,
		Token1BorrowExchangePrice: token1BorrowExchangePrice,
	}, nil
}

// bitField returns the width-bit (width <= 64) field of v starting at bit shift.
func bitField(v *uint256.Int, shift, width uint) uint64 {
	var t uint256.Int
	return t.Rsh(v, shift).Uint64() & (1<<width - 1)
}

func _calculateNumeratorAndDenominatorPrecisions(decimals int64) (*uint256.Int, *uint256.Int) {
	if decimals > TOKENS_DECIMALS_PRECISION {
		return big256.U1, big256.TenPow(decimals - TOKENS_DECIMALS_PRECISION)
	} else {
		return big256.TenPow(TOKENS_DECIMALS_PRECISION - decimals), big256.U1
	}
}

// _calcExchangePrice: every field below is at most 64 bits, so no product reaches 256 bits.
func _calcExchangePrice(exchangePricesAndConfig *uint256.Int, snapshotTimestamp uint64) (*uint256.Int, *uint256.Int, error) {
	var supplyExchangePrice, borrowExchangePrice, tmp uint256.Int
	supplyExchangePrice.SetUint64(bitField(exchangePricesAndConfig, BITS_EXCHANGE_PRICES_SUPPLY_EXCHANGE_PRICE, 64))
	borrowExchangePrice.SetUint64(bitField(exchangePricesAndConfig, BITS_EXCHANGE_PRICES_BORROW_EXCHANGE_PRICE, 64))

	if supplyExchangePrice.IsZero() || borrowExchangePrice.IsZero() {
		return nil, nil, ErrFluidLiquidityCalcsError
	}

	var temp uint256.Int
	temp.SetUint64(bitField(exchangePricesAndConfig, 0, 16))

	lastTimestamp := bitField(exchangePricesAndConfig, BITS_EXCHANGE_PRICES_LAST_TIMESTAMP, 33)
	var borrowRatio uint256.Int
	borrowRatio.SetUint64(bitField(exchangePricesAndConfig, BITS_EXCHANGE_PRICES_BORROW_RATIO, 15))

	if snapshotTimestamp < lastTimestamp {
		return nil, nil, ErrFluidLiquidityCalcsError
	}
	if snapshotTimestamp == lastTimestamp || temp.IsZero() || borrowRatio.Eq(big256.U1) {
		return &supplyExchangePrice, &borrowExchangePrice, nil
	}
	var secondsSinceLastUpdate uint256.Int
	secondsSinceLastUpdate.SetUint64(snapshotTimestamp - lastTimestamp)

	var borrowExchangePriceIncrease uint256.Int
	borrowExchangePriceIncrease.
		Mul(&borrowExchangePrice, &temp).
		Mul(&borrowExchangePriceIncrease, &secondsSinceLastUpdate)
	// Deployed LiquidityCalcs rounds borrow growth up; supply growth stays floored.
	tmp.Mul(SECONDS_PER_YEAR, FOUR_DECIMALS)
	borrowExchangePriceIncrease.Add(&borrowExchangePriceIncrease, &tmp).
		Sub(&borrowExchangePriceIncrease, big256.U1).
		Div(&borrowExchangePriceIncrease, &tmp)

	borrowExchangePrice.Add(&borrowExchangePrice, &borrowExchangePriceIncrease)

	temp.SetUint64(bitField(exchangePricesAndConfig, BITS_EXCHANGE_PRICES_SUPPLY_RATIO, 15))

	if temp.Eq(big256.U1) {
		return &supplyExchangePrice, &borrowExchangePrice, nil
	}

	var utilization uint256.Int
	utilization.SetUint64(bitField(exchangePricesAndConfig, BITS_EXCHANGE_PRICES_UTILIZATION, 14))
	if temp[0]&1 == 1 {
		temp.Rsh(&temp, 1)
		temp.Div(
			tmp.Mul(TenPow27, FOUR_DECIMALS),
			&temp,
		)

		utilization.Mul(&utilization, tmp.Add(TenPow27, &temp))

		temp.Div(&utilization, FOUR_DECIMALS)
	} else {
		temp.Rsh(&temp, 1)
		utilization.
			Mul(&utilization, TenPow27).
			Mul(&utilization, tmp.Add(FOUR_DECIMALS, &temp))

		temp.Div(&utilization, tmp.Mul(FOUR_DECIMALS, FOUR_DECIMALS))
	}

	// The divisor must be read before the multiplication below changes borrowRatio.
	borrowRatioIsInverted := borrowRatio[0]&1 == 1
	borrowRatio.Rsh(&borrowRatio, 1)
	tmp.Add(FOUR_DECIMALS, &borrowRatio)
	borrowRatio.Mul(&borrowRatio, TenPow27).Div(&borrowRatio, &tmp)
	if !borrowRatioIsInverted {
		borrowRatio.Sub(TenPow27, &borrowRatio) // x*1e27/(1e4+x) < 1e27
	}

	temp.Mul(&temp, FOUR_DECIMALS).
		Mul(&temp, &borrowRatio).
		Div(&temp, TenPow54)

	var borrowRate, revenueFee uint256.Int
	borrowRate.SetUint64(bitField(exchangePricesAndConfig, 0, 16))

	// A revenue fee above 100% makes the contract's checked subtraction revert.
	revenueFee.SetUint64(bitField(exchangePricesAndConfig, BITS_EXCHANGE_PRICES_FEE, 14))
	if _, underflow := revenueFee.SubOverflow(FOUR_DECIMALS, &revenueFee); underflow {
		return nil, nil, ErrFluidLiquidityCalcsError
	}

	temp.
		Mul(&temp, &borrowRate).
		Mul(&temp, &revenueFee)

	var num, den uint256.Int
	num.Mul(&supplyExchangePrice, &temp).Mul(&num, &secondsSinceLastUpdate)
	den.Mul(SECONDS_PER_YEAR, FOUR_DECIMALS).Mul(&den, FOUR_DECIMALS).Mul(&den, FOUR_DECIMALS)

	supplyExchangePrice.Add(&supplyExchangePrice, tmp.Div(&num, &den))

	return &supplyExchangePrice, &borrowExchangePrice, nil
}

var (
	u256FourDecimals = uint256.NewInt(10_000)
	u256TenDecimals  = uint256.NewInt(10_000_000_000)
	u256Precision    = uint256.NewInt(1_000_000_000_000) // Liquidity EXCHANGE_PRICES_PRECISION (1e12)
	u256MaxSqrtMove  = uint256.NewInt(2_000_000_000)
	u256MinSqrtMove  = uint256.NewInt(5)
)

// _verifyAmountLimits mirrors the swap module's 212004 bound: [1e4, 2^128).
func _verifyAmountLimits(amount *uint256.Int) error {
	if amount.Lt(u256FourDecimals) || amount.BitLen() > 128 {
		return ErrAmountOutOfLimits
	}
	return nil
}

// _verifyAdjustedAmountLimits mirrors the swap module's 212005 bound: [1e4, 2^86).
func _verifyAdjustedAmountLimits(amount *uint256.Int) error {
	if amount.Lt(u256FourDecimals) || amount.BitLen() > 86 {
		return ErrAdjustedAmountOutOfLimits
	}
	return nil
}

// _verifySqrtPriceX96ChangeLimits mirrors 212006. Prices are below 2^160, so the
// difference times 1e10 (< 2^34) stays below 2^194.
func _verifySqrtPriceX96ChangeLimits(sqrtPriceStartX96, sqrtPriceEndX96 *uint256.Int) error {
	var change uint256.Int
	if sqrtPriceEndX96.Gt(sqrtPriceStartX96) {
		change.Sub(sqrtPriceEndX96, sqrtPriceStartX96)
	} else {
		change.Sub(sqrtPriceStartX96, sqrtPriceEndX96)
	}
	change.Mul(&change, u256TenDecimals).Div(&change, sqrtPriceStartX96)
	if change.Gt(u256MaxSqrtMove) || change.Lt(u256MinSqrtMove) {
		return ErrSqrtPriceChangeOutOfBounds
	}
	return nil
}

func extractTokenReserves(tokenReserves *uint256.Int) (*uint256.Int, *uint256.Int) {
	var token0Reserves, token1Reserves uint256.Int
	token0Reserves.Rsh(tokenReserves, BITS_DEX_V2_TOKEN_RESERVES_TOKEN_0_RESERVES).And(&token0Reserves, X128)
	token1Reserves.Rsh(tokenReserves, BITS_DEX_V2_TOKEN_RESERVES_TOKEN_1_RESERVES).And(&token1Reserves, X128)
	return &token0Reserves, &token1Reserves
}

// tokenVars holds one token's conversion factors between normal and raw-adjusted units.
// They depend only on the pool snapshot (decimals, exchange prices at the snapshot
// timestamp), so a simulator computes them once.
type tokenVars struct {
	numerator, denominator, supplyPrice, borrowPrice uint256.Int
}

func newTokenVars(numerator, denominator, supplyPrice, borrowPrice *uint256.Int) tokenVars {
	return tokenVars{*numerator, *denominator, *supplyPrice, *borrowPrice}
}

func (v *tokenVars) price(d3 bool) *uint256.Int {
	if d3 {
		return &v.supplyPrice
	}
	return &v.borrowPrice
}

// toAdjusted is amount * 1e12 * numerator / (price * denominator).
// amount < 2^128 (checked by the caller), 1e12 < 2^40 and numerator <= 1e9 < 2^30, so the
// product stays below 2^198; price < 2^64 and denominator <= 1e9 keep the divisor below 2^94.
func (v *tokenVars) toAdjusted(dst, amount, price *uint256.Int) *uint256.Int {
	var den uint256.Int
	dst.Mul(amount, u256Precision).Mul(dst, &v.numerator)
	den.Mul(price, &v.denominator)
	return dst.Div(dst, &den)
}

// toAmount is adjusted * denominator * price / (numerator * 1e12).
// adjusted < 2^128, denominator <= 1e9 and price < 2^64: below 2^222.
func (v *tokenVars) toAmount(dst, adjusted, price *uint256.Int) *uint256.Int {
	var den uint256.Int
	dst.Mul(adjusted, &v.denominator).Mul(dst, price)
	den.Mul(&v.numerator, u256Precision)
	return dst.Div(dst, &den)
}
