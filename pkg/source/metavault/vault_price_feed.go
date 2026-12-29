package metavault

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
)

type VaultPriceFeed struct {
	IsSecondaryPriceEnabled bool         `json:"isSecondaryPriceEnabled"`
	MaxStrictPriceDeviation *uint256.Int `json:"maxStrictPriceDeviation"`
	PriceSampleSpace        *uint256.Int `json:"priceSampleSpace"`

	PriceDecimals         map[string]*uint256.Int `json:"priceDecimals"`
	SpreadBasisPoints     map[string]*uint256.Int `json:"spreadBasisPoints"`
	AdjustmentBasisPoints map[string]*uint256.Int `json:"adjustmentBasisPoints"`
	StrictStableTokens    map[string]bool         `json:"strictStableTokens"`
	IsAdjustmentAdditive  map[string]bool         `json:"isAdjustmentAdditive"`

	SecondaryPriceFeedAddress common.Address `json:"-"`
	SecondaryPriceFeed        IFastPriceFeed `json:"secondaryPriceFeed"`
	SecondaryPriceFeedVersion int            `json:"secondaryPriceFeedVersion"`

	PriceFeedsAddresses map[string]common.Address `json:"-"`
	PriceFeeds          map[string]*PriceFeed     `json:"priceFeeds"`
}

func NewVaultPriceFeed() *VaultPriceFeed {
	return &VaultPriceFeed{
		PriceDecimals:         make(map[string]*uint256.Int),
		SpreadBasisPoints:     make(map[string]*uint256.Int),
		AdjustmentBasisPoints: make(map[string]*uint256.Int),
		StrictStableTokens:    make(map[string]bool),
		IsAdjustmentAdditive:  make(map[string]bool),
		PriceFeedsAddresses:   make(map[string]common.Address),
		PriceFeeds:            make(map[string]*PriceFeed),
	}
}

const (
	VaultPriceFeedMethodIsSecondaryPriceEnabled = "isSecondaryPriceEnabled"
	VaultPriceFeedMethodMaxStrictPriceDeviation = "maxStrictPriceDeviation"
	VaultPriceFeedMethodPriceSampleSpace        = "priceSampleSpace"
	VaultPriceFeedMethodSecondaryPriceFeed      = "secondaryPriceFeed"

	VaultPriceFeedMethodPriceFeeds            = "priceFeeds"
	VaultPriceFeedMethodPriceDecimals         = "priceDecimals"
	VaultPriceFeedMethodSpreadBasisPoints     = "spreadBasisPoints"
	VaultPriceFeedMethodAdjustmentBasisPoints = "adjustmentBasisPoints"
	VaultPriceFeedMethodStrictStableTokens    = "strictStableTokens"
	VaultPriceFeedMethodIsAdjustmentAdditive  = "isAdjustmentAdditive"
)

func (pf *VaultPriceFeed) UnmarshalJSON(bytes []byte) error {
	var priceFeed struct {
		IsSecondaryPriceEnabled   bool                    `json:"isSecondaryPriceEnabled"`
		MaxStrictPriceDeviation   *uint256.Int            `json:"maxStrictPriceDeviation"`
		PriceSampleSpace          *uint256.Int            `json:"priceSampleSpace"`
		PriceDecimals             map[string]*uint256.Int `json:"priceDecimals"`
		SpreadBasisPoints         map[string]*uint256.Int `json:"spreadBasisPoints"`
		AdjustmentBasisPoints     map[string]*uint256.Int `json:"adjustmentBasisPoints"`
		StrictStableTokens        map[string]bool         `json:"strictStableTokens"`
		IsAdjustmentAdditive      map[string]bool         `json:"isAdjustmentAdditive"`
		SecondaryPriceFeedVersion int                     `json:"secondaryPriceFeedVersion"`
		PriceFeeds                map[string]*PriceFeed   `json:"priceFeeds"`
		SecondaryPriceFeed        json.RawMessage         `json:"secondaryPriceFeed"`
	}

	if err := json.Unmarshal(bytes, &priceFeed); err != nil {
		return err
	}

	pf.IsSecondaryPriceEnabled = priceFeed.IsSecondaryPriceEnabled
	pf.MaxStrictPriceDeviation = priceFeed.MaxStrictPriceDeviation
	pf.PriceSampleSpace = priceFeed.PriceSampleSpace
	pf.PriceDecimals = priceFeed.PriceDecimals
	pf.SpreadBasisPoints = priceFeed.SpreadBasisPoints
	pf.AdjustmentBasisPoints = priceFeed.AdjustmentBasisPoints
	pf.StrictStableTokens = priceFeed.StrictStableTokens
	pf.IsAdjustmentAdditive = priceFeed.IsAdjustmentAdditive
	pf.SecondaryPriceFeedVersion = priceFeed.SecondaryPriceFeedVersion
	pf.PriceFeeds = priceFeed.PriceFeeds

	if err := pf.UnmarshalJSONSecondaryPriceFeed(priceFeed.SecondaryPriceFeed); err != nil {
		return err
	}

	return nil
}

func (pf *VaultPriceFeed) UnmarshalJSONSecondaryPriceFeed(data json.RawMessage) error {
	switch pf.SecondaryPriceFeedVersion {
	case 1:
		var secondaryPriceFeed FastPriceFeedV1

		if err := json.Unmarshal(data, &secondaryPriceFeed); err != nil {
			return err
		}

		pf.SecondaryPriceFeed = &secondaryPriceFeed
	case 2:
		var secondaryPriceFeed FastPriceFeedV2

		if err := json.Unmarshal(data, &secondaryPriceFeed); err != nil {
			return err
		}

		pf.SecondaryPriceFeed = &secondaryPriceFeed
	default:
		return ErrInvalidSecondaryPriceFeedVersion
	}

	return nil
}

func (pf *VaultPriceFeed) GetPrice(token string, maximise bool, _ bool, _ bool) (*uint256.Int, error) {
	price, err := pf.getPriceV1(token, maximise)
	if err != nil {
		return nil, err
	}

	adjustmentBps := pf.AdjustmentBasisPoints[token]

	if !adjustmentBps.IsZero() {
		isAdditive := pf.IsAdjustmentAdditive[token]

		factor := subBps(adjustmentBps)
		if isAdditive {
			factor.Add(BasisPointsDivisor, adjustmentBps)
		}
		if price, err = mulBps(price, factor); err != nil {
			return nil, err
		}
	}

	return price, nil
}

func (pf *VaultPriceFeed) getPriceV1(token string, maximise bool) (*uint256.Int, error) {
	price, err := pf.getPrimaryPrice(token, maximise)
	if err != nil {
		return nil, err
	}

	if pf.IsSecondaryPriceEnabled {
		price = pf.getSecondaryPrice(token, price, maximise)
	}

	if pf.StrictStableTokens[token] {
		var delta uint256.Int
		if absDiff(&delta, price, OneUSD); !delta.Gt(pf.MaxStrictPriceDeviation) {
			return OneUSD, nil
		}

		if maximise && price.Gt(OneUSD) {
			return price, nil
		}

		if !maximise && price.Lt(OneUSD) {
			return price, nil
		}

		return OneUSD, nil
	}

	spreadBasisPoint := pf.SpreadBasisPoints[token]

	factor := subBps(spreadBasisPoint)
	if maximise {
		factor.Add(BasisPointsDivisor, spreadBasisPoint)
	}
	return mulBps(price, factor)
}

func (pf *VaultPriceFeed) getPrimaryPrice(token string, maximise bool) (*uint256.Int, error) {
	priceFeed, ok := pf.PriceFeeds[token]
	if !ok {
		return nil, ErrVaultPriceFeedInvalidPriceFeed
	}

	var price *int256.Int
	roundID := priceFeed.LatestRound()

	for i := uint64(0); pf.PriceSampleSpace.GtUint64(i); i++ {
		if !roundID.GtUint64(i) {
			break
		}

		var p *int256.Int
		if i == 0 {
			p = priceFeed.LatestAnswer()
		} else {
			var id uint256.Int
			_, p, _, _, _ = priceFeed.GetRoundData(id.SubUint64(roundID, i))
		}

		if p == nil || p.Sign() <= 0 { // nil: getRoundData failed
			return nil, ErrVaultPriceFeedInvalidPrice
		}

		if price == nil {
			price = p
			continue
		}

		if maximise && p.Gt(price) {
			price = p
			continue
		}

		if !maximise && p.Lt(price) {
			price = p
		}
	}

	if price == nil {
		return nil, ErrVaultPriceFeedCouldNotFetchPrice
	}

	priceDecimal := pf.PriceDecimals[token]
	res, overflow := new(uint256.Int).MulOverflow((*uint256.Int)(price), PricePrecision)
	if overflow {
		return nil, ErrVaultPriceFeedInvalidPrice
	}
	return res.Div(res, big256.TenPow(priceDecimal.Uint64())), nil
}

func (pf *VaultPriceFeed) getSecondaryPrice(token string, referencePrice *uint256.Int, maximise bool) *uint256.Int {
	if pf.SecondaryPriceFeed == nil {
		return referencePrice
	}

	return pf.SecondaryPriceFeed.GetPrice(token, referencePrice, maximise)
}

// mulBps returns price * factor / BasisPointsDivisor, failing where the contract's checked mul reverts.
func mulBps(price, factor *uint256.Int) (*uint256.Int, error) {
	res, overflow := new(uint256.Int).MulOverflow(price, factor)
	if overflow {
		return nil, ErrVaultPriceFeedInvalidPrice
	}
	return res.Div(res, BasisPointsDivisor), nil
}
