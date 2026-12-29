package fxdx

import (
	"time"

	"github.com/holiman/uint256"
)

type FastPriceFeed struct {
	DisableFastPriceVoteCount     *uint256.Int             `json:"disableFastPriceVoteCount"`
	IsSpreadEnabled               bool                     `json:"isSpreadEnabled"`
	LastUpdatedAt                 *uint256.Int             `json:"lastUpdatedAt"`
	MaxDeviationBasisPoints       *uint256.Int             `json:"maxDeviationBasisPoints"`
	MinAuthorizations             *uint256.Int             `json:"minAuthorizations"`
	PriceDuration                 *uint256.Int             `json:"priceDuration"`
	MaxPriceUpdateDelay           *uint256.Int             `json:"maxPriceUpdateDelay"`
	SpreadBasisPointsIfChainError *uint256.Int             `json:"spreadBasisPointsIfChainError"`
	SpreadBasisPointsIfInactive   *uint256.Int             `json:"spreadBasisPointsIfInactive"`
	Prices                        map[string]*uint256.Int  `json:"prices"`
	PriceData                     map[string]PriceDataItem `json:"priceData"`
	MaxCumulativeDeltaDiffs       map[string]*uint256.Int  `json:"maxCumulativeDeltaDiffs"`
}

type PriceDataItem struct {
	RefPrice            *uint256.Int `json:"refPrice"`
	RefTime             *uint256.Int `json:"refTime"`
	CumulativeRefDelta  *uint256.Int `json:"cumulativeRefDelta"`
	CumulativeFastDelta *uint256.Int `json:"cumulativeFastDelta"`
}

func NewFastPriceFeed() *FastPriceFeed {
	return &FastPriceFeed{
		Prices:                  make(map[string]*uint256.Int),
		PriceData:               make(map[string]PriceDataItem),
		MaxCumulativeDeltaDiffs: make(map[string]*uint256.Int),
	}
}

const (
	fastPriceFeedMethodDisableFastPriceVoteCount     = "disableFastPriceVoteCount"
	fastPriceFeedMethodIsSpreadEnabled               = "isSpreadEnabled"
	fastPriceFeedMethodLastUpdatedAt                 = "lastUpdatedAt"
	fastPriceFeedMethodMaxDeviationBasisPoints       = "maxDeviationBasisPoints"
	fastPriceFeedMethodMinAuthorizations             = "minAuthorizations"
	fastPriceFeedMethodPriceDuration                 = "priceDuration"
	fastPriceFeedMethodMaxPriceUpdateDelay           = "maxPriceUpdateDelay"
	fastPriceFeedMethodSpreadBasisPointsIfChainError = "spreadBasisPointsIfChainError"
	fastPriceFeedMethodSpreadBasisPointsIfInactive   = "spreadBasisPointsIfInactive"
	fastPriceFeedMethodPrices                        = "prices"
	fastPriceFeedMethodMaxCumulativeDeltaDiffs       = "maxCumulativeDeltaDiffs"
	fastPriceFeedMethodGetPriceData                  = "getPriceData"
)

func (pf *FastPriceFeed) GetPrice(token string, refPrice *uint256.Int, maximise bool) *uint256.Int {
	if time.Now().Unix() > int64(pf.LastUpdatedAt.Uint64())+int64(pf.MaxPriceUpdateDelay.Uint64()) {
		price := subBps(pf.SpreadBasisPointsIfChainError)
		if maximise {
			price.Add(BasisPointsDivisor, pf.SpreadBasisPointsIfChainError)
		}
		return price.Div(price.Mul(refPrice, price), BasisPointsDivisor)
	}

	if time.Now().Unix() > int64(pf.LastUpdatedAt.Uint64())+int64(pf.PriceDuration.Uint64()) {
		price := subBps(pf.SpreadBasisPointsIfInactive)
		if maximise {
			price.Add(BasisPointsDivisor, pf.SpreadBasisPointsIfInactive)
		}
		return price.Div(price.Mul(refPrice, price), BasisPointsDivisor)
	}

	fastPrice := pf.Prices[token]
	if fastPrice.IsZero() {
		return refPrice
	}

	if refPrice.IsZero() { // no primary price: the quote fails on it
		return refPrice
	}

	var diffBasisPoints uint256.Int
	absDiff(&diffBasisPoints, refPrice, fastPrice)
	diffBasisPoints.Div(diffBasisPoints.Mul(&diffBasisPoints, BasisPointsDivisor), refPrice)

	hasSpread := !pf.favorFastPrice(token) || diffBasisPoints.Gt(pf.MaxDeviationBasisPoints)

	if hasSpread {
		if maximise {
			if refPrice.Gt(fastPrice) {
				return refPrice
			}

			return fastPrice
		}

		if refPrice.Lt(fastPrice) {
			return refPrice
		}

		return fastPrice
	}

	return fastPrice
}

func (pf *FastPriceFeed) favorFastPrice(token string) bool {
	if pf.IsSpreadEnabled {
		return false
	}

	if !pf.DisableFastPriceVoteCount.Lt(pf.MinAuthorizations) {
		return false
	}

	_, _, cumulativeRefDelta, cumulativeFastDelta := pf.getPriceData(token)

	var delta uint256.Int
	if cumulativeFastDelta.Gt(cumulativeRefDelta) &&
		delta.Sub(cumulativeFastDelta, cumulativeRefDelta).Gt(pf.MaxCumulativeDeltaDiffs[token]) {
		return false
	}

	return true
}

func (pf *FastPriceFeed) getPriceData(token string) (*uint256.Int, *uint256.Int, *uint256.Int, *uint256.Int) {
	priceDataItem := pf.PriceData[token]

	return priceDataItem.RefPrice,
		priceDataItem.RefTime,
		priceDataItem.CumulativeRefDelta,
		priceDataItem.CumulativeFastDelta
}
