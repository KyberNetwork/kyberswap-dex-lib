package gmx

import (
	"time"

	"github.com/holiman/uint256"
)

type FastPriceFeedV1 struct {
	DisableFastPriceVoteCount *uint256.Int            `json:"disableFastPriceVoteCount,omitempty"`
	IsSpreadEnabled           bool                    `json:"isSpreadEnabled,omitempty"`
	LastUpdatedAt             *uint256.Int            `json:"lastUpdatedAt,omitempty"`
	MaxDeviationBasisPoints   *uint256.Int            `json:"maxDeviationBasisPoints,omitempty"`
	MinAuthorizations         *uint256.Int            `json:"minAuthorizations,omitempty"`
	PriceDuration             *uint256.Int            `json:"priceDuration,omitempty"`
	VolBasisPoints            *uint256.Int            `json:"volBasisPoints,omitempty"`
	Prices                    map[string]*uint256.Int `json:"prices,omitempty"`
}

func (pf *FastPriceFeedV1) GetVersion() int {
	return int(secondaryPriceFeedVersion1)
}

func NewFastPriceFeedV1() *FastPriceFeedV1 {
	return &FastPriceFeedV1{
		Prices: make(map[string]*uint256.Int),
	}
}

const (
	fastPriceFeedMethodV1DisableFastPriceVoteCount = "disableFastPriceVoteCount"
	fastPriceFeedMethodV1IsSpreadEnabled           = "isSpreadEnabled"
	fastPriceFeedMethodV1LastUpdatedAt             = "lastUpdatedAt"
	fastPriceFeedMethodV1MaxDeviationBasisPoints   = "maxDeviationBasisPoints"
	fastPriceFeedMethodV1MinAuthorizations         = "minAuthorizations"
	fastPriceFeedMethodV1PriceDuration             = "priceDuration"
	fastPriceFeedMethodV1Prices                    = "prices"
	fastPriceFeedMethodV1VolBasisPoints            = "volBasisPoints"
)

func (pf *FastPriceFeedV1) GetPrice(token string, refPrice *uint256.Int, maximise bool) *uint256.Int {
	if time.Now().Unix() > int64(pf.LastUpdatedAt.Uint64())+int64(pf.PriceDuration.Uint64()) {
		return refPrice
	}

	fastPrice := pf.Prices[token]
	if fastPrice.IsZero() {
		return refPrice
	}

	maxPrice := new(uint256.Int).Add(BasisPointsDivisor, pf.MaxDeviationBasisPoints)
	maxPrice.Div(maxPrice.Mul(refPrice, maxPrice), BasisPointsDivisor)
	minPrice := subBps(pf.MaxDeviationBasisPoints)
	minPrice.Div(minPrice.Mul(refPrice, minPrice), BasisPointsDivisor)

	if pf.favorFastPrice() {
		if fastPrice.Cmp(minPrice) >= 0 && fastPrice.Cmp(maxPrice) <= 0 {
			if maximise {
				if refPrice.Gt(fastPrice) {
					volPrice := new(uint256.Int).Add(BasisPointsDivisor, pf.VolBasisPoints)
					volPrice.Div(volPrice.Mul(fastPrice, volPrice), BasisPointsDivisor)

					if volPrice.Gt(refPrice) {
						return refPrice
					} else {
						return volPrice
					}
				}

				return fastPrice
			}

			if refPrice.Lt(fastPrice) {
				volPrice := subBps(pf.VolBasisPoints)
				volPrice.Div(volPrice.Mul(fastPrice, volPrice), BasisPointsDivisor)

				if volPrice.Lt(refPrice) {
					return refPrice
				} else {
					return volPrice
				}
			}

			return fastPrice
		}
	}

	if maximise {
		if refPrice.Gt(fastPrice) {
			return refPrice
		}

		if fastPrice.Gt(maxPrice) {
			return maxPrice
		} else {
			return fastPrice
		}
	}

	if refPrice.Lt(fastPrice) {
		return refPrice
	}

	if fastPrice.Lt(minPrice) {
		return minPrice
	} else {
		return fastPrice
	}
}

func (pf *FastPriceFeedV1) favorFastPrice() bool {
	if pf.IsSpreadEnabled {
		return false
	}

	if !pf.DisableFastPriceVoteCount.Lt(pf.MinAuthorizations) {
		return false
	}

	return true
}
