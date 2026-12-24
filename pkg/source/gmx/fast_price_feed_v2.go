package gmx

import (
	"time"

	"github.com/holiman/uint256"
)

type FastPriceFeedV2 struct {
	DisableFastPriceVoteCount     *uint256.Int             `json:"disableFastPriceVoteCount,omitempty"`
	IsSpreadEnabled               bool                     `json:"isSpreadEnabled,omitempty"`
	LastUpdatedAt                 *uint256.Int             `json:"lastUpdatedAt,omitempty"`
	MaxDeviationBasisPoints       *uint256.Int             `json:"maxDeviationBasisPoints,omitempty"`
	MinAuthorizations             *uint256.Int             `json:"minAuthorizations,omitempty"`
	PriceDuration                 *uint256.Int             `json:"priceDuration,omitempty"`
	MaxPriceUpdateDelay           *uint256.Int             `json:"maxPriceUpdateDelay,omitempty"`
	SpreadBasisPointsIfChainError *uint256.Int             `json:"spreadBasisPointsIfChainError,omitempty"`
	SpreadBasisPointsIfInactive   *uint256.Int             `json:"spreadBasisPointsIfInactive,omitempty"`
	Prices                        map[string]*uint256.Int  `json:"prices,omitempty"`
	PriceData                     map[string]PriceDataItem `json:"priceData,omitempty"`
	MaxCumulativeDeltaDiffs       map[string]*uint256.Int  `json:"maxCumulativeDeltaDiffs,omitempty"`
}

type PriceDataItem struct {
	RefPrice            *uint256.Int `json:"refPrice"`
	RefTime             uint64       `json:"refTime"`
	CumulativeRefDelta  uint64       `json:"cumulativeRefDelta"`
	CumulativeFastDelta uint64       `json:"cumulativeFastDelta"`
}

func (pf *FastPriceFeedV2) GetVersion() int {
	return int(secondaryPriceFeedVersion2)
}

func NewFastPriceFeedV2() *FastPriceFeedV2 {
	return &FastPriceFeedV2{
		Prices:                  make(map[string]*uint256.Int),
		PriceData:               make(map[string]PriceDataItem),
		MaxCumulativeDeltaDiffs: make(map[string]*uint256.Int),
	}
}

const (
	fastPriceFeedMethodV2DisableFastPriceVoteCount     = "disableFastPriceVoteCount"
	fastPriceFeedMethodV2IsSpreadEnabled               = "isSpreadEnabled"
	fastPriceFeedMethodV2LastUpdatedAt                 = "lastUpdatedAt"
	fastPriceFeedMethodV2MaxDeviationBasisPoints       = "maxDeviationBasisPoints"
	fastPriceFeedMethodV2MinAuthorizations             = "minAuthorizations"
	fastPriceFeedMethodV2PriceDuration                 = "priceDuration"
	fastPriceFeedMethodV2MaxPriceUpdateDelay           = "maxPriceUpdateDelay"
	fastPriceFeedMethodV2SpreadBasisPointsIfChainError = "spreadBasisPointsIfChainError"
	fastPriceFeedMethodV2SpreadBasisPointsIfInactive   = "spreadBasisPointsIfInactive"
	fastPriceFeedMethodV2Prices                        = "prices"
	fastPriceFeedMethodV2MaxCumulativeDeltaDiffs       = "maxCumulativeDeltaDiffs"
	fastPriceFeedMethodV2GetPriceData                  = "getPriceData"
)

func (pf *FastPriceFeedV2) GetPrice(token string, refPrice *uint256.Int, maximise bool) *uint256.Int {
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

func (pf *FastPriceFeedV2) favorFastPrice(token string) bool {
	if pf.IsSpreadEnabled {
		return false
	}

	if !pf.DisableFastPriceVoteCount.Lt(pf.MinAuthorizations) {
		return false
	}

	data := pf.PriceData[token]

	if data.CumulativeFastDelta > data.CumulativeRefDelta &&
		pf.MaxCumulativeDeltaDiffs[token].LtUint64(data.CumulativeFastDelta-data.CumulativeRefDelta) {
		return false
	}

	return true
}
