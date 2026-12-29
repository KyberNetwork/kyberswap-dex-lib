package lotflow

import (
	"errors"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
)

// NAV of one LOT, as the hook reads it from NavGuard.checkedNavPerUnit18 (MemeFiLP
// contracts/src/NavGuard.sol) with spot prices from BasketFactory.spotUsd18 / SpotLib.price18.

// NavGuardParams is NavGuard.Params.
type NavGuardParams struct {
	NavTolBps      uint64
	StaleTolBps    uint64
	MaxFeedAge     uint64 // seconds
	MinCoverageBps uint64
}

// FeedState is a constituent's Chainlink feed: latestRoundData().answer / updatedAt and decimals().
type FeedState struct {
	Answer    *int256.Int
	Decimals  int
	UpdatedAt uint64
}

// NavConstituent is one basket constituent as NavGuard sees it.
type NavConstituent struct {
	Unit          *uint256.Int // wei of stock per 1e18 LOT
	SpotUsd18     *uint256.Int // BasketFactory.spotUsd18(stock)
	StockDecimals int
	Feed          *FeedState // nil = NavGuard.feedOf(stock) == address(0)
	OraclePaused  bool       // stock.oraclePaused() == true (an unreadable call counts as false)
}

// SpotUsd18 is SpotLib.price18: USD (1e18) per whole stock token from the registry price pool's
// sqrtPriceX96.
func SpotUsd18(sqrtPriceX96 *uint256.Int, stockIsCurrency0 bool, stockDec, stableDec int) (*uint256.Int, error) {
	if sqrtPriceX96.IsZero() {
		return nil, errors.New("lotflow: SpotLib ZeroSqrtPrice")
	}
	ratioX128 := mulDiv(sqrtPriceX96, sqrtPriceX96, bigQ64)
	if stockIsCurrency0 {
		return mulDiv(ratioX128, mul(bigE18, pow10(stockDec)),
			mul(bigQ128, pow10(stableDec))), nil
	}
	if ratioX128.IsZero() {
		return nil, errors.New("lotflow: SpotLib division by zero")
	}
	p := mulDiv(mul(bigQ128, bigE18), pow10(stockDec), ratioX128)
	return p.Div(p, pow10(stableDec)), nil
}

// CheckedNavPerUnit18 is NavGuard.checkedNavPerUnit18: the spot NAV of 1e18 LOT, required to agree
// with the Chainlink NAV (spot standing in where a stock has no feed) within navTolBps, or within
// staleTolBps when any feed is stale (updatedAt + maxFeedAge < timestamp) or any fed stock reports
// oraclePaused; and the fed share of spot NAV must reach minCoverageBps. timestamp is block.timestamp.
func CheckedNavPerUnit18(cs []NavConstituent, p NavGuardParams, timestamp uint64) (*uint256.Int, error) {
	spot, cl, covered := new(uint256.Int), new(uint256.Int), new(uint256.Int)
	stale := false
	for _, c := range cs {
		one := pow10(c.StockDecimals)
		spotVal := mulDiv(c.Unit, c.SpotUsd18, one)
		spot = add(spot, spotVal)
		if c.Feed == nil {
			cl = add(cl, spotVal)
			continue
		}
		if c.Feed.Answer.Sign() <= 0 || c.Feed.UpdatedAt == 0 {
			return nil, ErrBadFeedAnswer
		}
		feedStale := c.Feed.UpdatedAt+p.MaxFeedAge < timestamp || c.OraclePaused
		px18 := mul(unsignedOf(c.Feed.Answer), pow10(18-c.Feed.Decimals))
		cl = add(cl, mulDiv(c.Unit, px18, one))
		covered = add(covered, spotVal)
		if feedStale {
			stale = true
		}
	}
	if spot.IsZero() {
		return nil, ErrZeroNav
	}
	coveredBps := mulDiv(covered, bigBps, spot).Uint64()
	if coveredBps < p.MinCoverageBps {
		return nil, &FeedCoverageTooLowError{CoveredBps: coveredBps, MinCoverageBps: p.MinCoverageBps}
	}
	diff := absDiff(spot, cl)
	tol := p.NavTolBps
	if stale {
		tol = p.StaleTolBps
	}
	if mul(diff, bigBps).Gt(mul(cl, uint256.NewInt(tol))) {
		return nil, &NavMismatchError{Spot: spot, Chainlink: cl}
	}
	return spot, nil
}
