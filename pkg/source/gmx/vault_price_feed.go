package gmx

import (
	"strconv"

	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type VaultPriceFeed struct {
	Address string `json:"-"`

	BNB                        string        `json:"bnb,omitempty"`
	BTC                        string        `json:"btc,omitempty"`
	ETH                        string        `json:"eth,omitempty"`
	FavorPrimaryPrice          bool          `json:"favorPrimaryPrice,omitempty"`
	IsAmmEnabled               bool          `json:"isAmmEnabled,omitempty"`
	IsSecondaryPriceEnabled    bool          `json:"isSecondaryPriceEnabled,omitempty"`
	MaxStrictPriceDeviation    *uint256.Int  `json:"maxStrictPriceDeviation,omitempty"`
	PriceSampleSpace           *uint256.Int  `json:"priceSampleSpace,omitempty"`
	SpreadThresholdBasisPoints *uint256.Int  `json:"spreadThresholdBasisPoints,omitempty"`
	UseV2Pricing               bool          `json:"useV2Pricing,omitempty"`
	PriceFeedType              PriceFeedType `json:"priceFeedType,omitempty"`

	PriceDecimals         map[string]*uint256.Int `json:"priceDecimals,omitempty"`
	SpreadBasisPoints     map[string]*uint256.Int `json:"spreadBasisPoints,omitempty"`
	AdjustmentBasisPoints map[string]*uint256.Int `json:"adjustmentBasisPoints,omitempty"`
	StrictStableTokens    map[string]bool         `json:"strictStableTokens,omitempty"`
	IsAdjustmentAdditive  map[string]bool         `json:"isAdjustmentAdditive,omitempty"`

	BNBBUSDAddress common.Address `json:"-"`
	BNBBUSD        *PancakePair   `json:"bnbBusd,omitempty"`

	BTCBNBAddress common.Address `json:"-"`
	BTCBNB        *PancakePair   `json:"btcBnb,omitempty"`

	ETHBNBAddress common.Address `json:"-"`
	ETHBNB        *PancakePair   `json:"ethBnb,omitempty"`

	ChainlinkFlagsAddress common.Address  `json:"-"`
	ChainlinkFlags        *ChainlinkFlags `json:"chainlinkFlags,omitempty"`

	SecondaryPriceFeedAddress common.Address `json:"-"`
	SecondaryPriceFeed        IFastPriceFeed `json:"secondaryPriceFeed,omitempty"`
	SecondaryPriceFeedVersion int            `json:"secondaryPriceFeedVersion,omitempty"`

	PriceFeedsAddresses map[string]common.Address `json:"-"`
	PriceFeeds          map[string]*PriceFeed     `json:"priceFeeds,omitempty"`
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
	vaultPriceFeedMethodBNB                        = "bnb"
	vaultPriceFeedMethodBNBBUSD                    = "bnbBusd"
	vaultPriceFeedMethodBTC                        = "btc"
	vaultPriceFeedMethodBTCBNB                     = "btcBnb"
	vaultPriceFeedMethodChainlinkFlags             = "chainlinkFlags"
	vaultPriceFeedMethodETH                        = "eth"
	vaultPriceFeedMethodETHBNB                     = "ethBnb"
	vaultPriceFeedMethodFavorPrimaryPrice          = "favorPrimaryPrice"
	vaultPriceFeedMethodIsAmmEnabled               = "isAmmEnabled"
	vaultPriceFeedMethodIsSecondaryPriceEnabled    = "isSecondaryPriceEnabled"
	vaultPriceFeedMethodMaxStrictPriceDeviation    = "maxStrictPriceDeviation"
	vaultPriceFeedMethodPriceSampleSpace           = "priceSampleSpace"
	vaultPriceFeedMethodSecondaryPriceFeed         = "secondaryPriceFeed"
	vaultPriceFeedMethodSpreadThresholdBasisPoints = "spreadThresholdBasisPoints"
	vaultPriceFeedMethodUseV2Pricing               = "useV2Pricing"

	vaultPriceFeedMethodPriceFeeds            = "priceFeeds"
	vaultPriceFeedMethodPriceDecimals         = "priceDecimals"
	vaultPriceFeedMethodSpreadBasisPoints     = "spreadBasisPoints"
	vaultPriceFeedMethodAdjustmentBasisPoints = "adjustmentBasisPoints"
	vaultPriceFeedMethodStrictStableTokens    = "strictStableTokens"
	vaultPriceFeedMethodIsAdjustmentAdditive  = "isAdjustmentAdditive"
	vaultPriceFeedMethodGetPrimaryPrice       = "getPrimaryPrice"
)

func (pf *VaultPriceFeed) UnmarshalJSON(bytes []byte) error {
	var priceFeed struct {
		BNB                        string                  `json:"bnb"`
		BTC                        string                  `json:"btc"`
		ETH                        string                  `json:"eth"`
		FavorPrimaryPrice          bool                    `json:"favorPrimaryPrice"`
		IsAmmEnabled               bool                    `json:"isAmmEnabled"`
		IsSecondaryPriceEnabled    bool                    `json:"isSecondaryPriceEnabled"`
		MaxStrictPriceDeviation    *uint256.Int            `json:"maxStrictPriceDeviation"`
		PriceSampleSpace           *uint256.Int            `json:"priceSampleSpace"`
		SpreadThresholdBasisPoints *uint256.Int            `json:"spreadThresholdBasisPoints"`
		UseV2Pricing               bool                    `json:"useV2Pricing"`
		PriceFeedType              PriceFeedType           `json:"priceFeedType"`
		PriceDecimals              map[string]*uint256.Int `json:"priceDecimals"`
		SpreadBasisPoints          map[string]*uint256.Int `json:"spreadBasisPoints"`
		AdjustmentBasisPoints      map[string]*uint256.Int `json:"adjustmentBasisPoints"`
		StrictStableTokens         map[string]bool         `json:"strictStableTokens"`
		IsAdjustmentAdditive       map[string]bool         `json:"isAdjustmentAdditive"`
		BNBBUSD                    *PancakePair            `json:"bnbBusd"`
		BTCBNB                     *PancakePair            `json:"btcBnb"`
		ETHBNB                     *PancakePair            `json:"ethBnb"`
		ChainlinkFlags             *ChainlinkFlags         `json:"chainlinkFlags"`
		SecondaryPriceFeedVersion  int                     `json:"secondaryPriceFeedVersion"`
		PriceFeeds                 map[string]*PriceFeed   `json:"priceFeeds"`
	}

	if err := json.Unmarshal(bytes, &priceFeed); err != nil {
		return err
	}

	pf.BNB = priceFeed.BNB
	pf.BTC = priceFeed.BTC
	pf.ETH = priceFeed.ETH
	pf.FavorPrimaryPrice = priceFeed.FavorPrimaryPrice
	pf.IsAmmEnabled = priceFeed.IsAmmEnabled
	pf.IsSecondaryPriceEnabled = priceFeed.IsSecondaryPriceEnabled
	pf.MaxStrictPriceDeviation = priceFeed.MaxStrictPriceDeviation
	pf.PriceSampleSpace = priceFeed.PriceSampleSpace
	pf.SpreadThresholdBasisPoints = priceFeed.SpreadThresholdBasisPoints
	pf.UseV2Pricing = priceFeed.UseV2Pricing
	pf.PriceFeedType = priceFeed.PriceFeedType
	pf.PriceDecimals = priceFeed.PriceDecimals
	pf.SpreadBasisPoints = priceFeed.SpreadBasisPoints
	pf.AdjustmentBasisPoints = priceFeed.AdjustmentBasisPoints
	pf.StrictStableTokens = priceFeed.StrictStableTokens
	pf.IsAdjustmentAdditive = priceFeed.IsAdjustmentAdditive
	pf.BNBBUSD = priceFeed.BNBBUSD
	pf.BTCBNB = priceFeed.BTCBNB
	pf.ETHBNB = priceFeed.ETHBNB
	pf.ChainlinkFlags = priceFeed.ChainlinkFlags
	pf.SecondaryPriceFeedVersion = priceFeed.SecondaryPriceFeedVersion
	pf.PriceFeeds = priceFeed.PriceFeeds

	if err := pf.UnmarshalJSONSecondaryPriceFeed(bytes); err != nil {
		return err
	}

	return nil
}

func (pf *VaultPriceFeed) UnmarshalJSONSecondaryPriceFeed(bytes []byte) error {
	switch pf.SecondaryPriceFeedVersion {
	case 1:
		var priceFeed struct {
			SecondaryPriceFeed *FastPriceFeedV1 `json:"secondaryPriceFeed"`
		}

		if err := json.Unmarshal(bytes, &priceFeed); err != nil {
			return nil
		}

		pf.SecondaryPriceFeed = priceFeed.SecondaryPriceFeed
	case 2:
		var priceFeed struct {
			SecondaryPriceFeed *FastPriceFeedV2 `json:"secondaryPriceFeed"`
		}

		if err := json.Unmarshal(bytes, &priceFeed); err != nil {
			return nil
		}

		pf.SecondaryPriceFeed = priceFeed.SecondaryPriceFeed
	default:
		return ErrInvalidSecondaryPriceFeedVersion
	}

	return nil
}

func (pf *VaultPriceFeed) GetPrice(token string, maximise bool, includeAmmPrice bool, _ bool) (*uint256.Int, error) {
	var price *uint256.Int
	var err error

	if pf.UseV2Pricing {
		price, err = pf.getPriceV2(token, maximise, includeAmmPrice)
		if err != nil {
			return nil, err
		}
	} else {
		price, err = pf.getPriceV1(token, maximise, includeAmmPrice)
		if err != nil {
			return nil, err
		}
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

func (pf *VaultPriceFeed) getPriceV1(token string, maximise bool, includeAmmPrice bool) (*uint256.Int, error) {
	price, err := pf.getPrimaryPrice(token, maximise)
	if err != nil {
		return nil, err
	}

	if includeAmmPrice && pf.IsAmmEnabled {
		ammPrice := pf.getAmmPrice(token)
		if !ammPrice.IsZero() {
			if maximise == ammPrice.Gt(price) {
				price = ammPrice
			}
			if !maximise && ammPrice.Lt(price) {
				price = ammPrice
			}
		}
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

	if maximise {
		price = new(uint256.Int).Mul(
			price,
			new(uint256.Int).Add(BasisPointsDivisor, spreadBasisPoint),
		)
	} else {
		price = new(uint256.Int).Mul(
			price,
			new(uint256.Int).Sub(BasisPointsDivisor, spreadBasisPoint),
		)
	}
	return price.Div(price, BasisPointsDivisor), nil
}

func (pf *VaultPriceFeed) getPriceV2(token string, maximise bool, includeAmmPrice bool) (*uint256.Int, error) {
	price, err := pf.getPrimaryPrice(token, maximise)
	if err != nil {
		return nil, err
	}

	if includeAmmPrice && pf.IsAmmEnabled {
		price = pf.getAmmPriceV2(token, maximise, price)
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

	if maximise {
		price = new(uint256.Int).Mul(
			price,
			new(uint256.Int).Add(BasisPointsDivisor, spreadBasisPoint),
		)
	} else {
		price = new(uint256.Int).Mul(
			price,
			new(uint256.Int).Sub(BasisPointsDivisor, spreadBasisPoint),
		)
	}
	return price.Div(price, BasisPointsDivisor), nil
}

func (pf *VaultPriceFeed) getPrimaryPrice(token string, maximise bool) (*uint256.Int, error) {
	priceFeed, ok := pf.PriceFeeds[token]
	if !ok {
		return nil, ErrVaultPriceFeedInvalidPriceFeed
	}

	if pf.ChainlinkFlags != nil {
		isRaised := pf.ChainlinkFlags.GetFlag(FlagArbitrumSeqOffline)

		if isRaised {
			return nil, ErrVaultPriceFeedChainlinkFeedsNotUpdated
		}
	}

	if pf.PriceFeedType == PriceFeedTypeDirect {
		// direct answers are the vault price feed's uint256 output, bit for bit
		if answer := priceFeed.Answers[strconv.FormatBool(maximise)]; answer != nil {
			return (*uint256.Int)(answer), nil
		}
		return big256.U0, nil
	} else if pf.PriceSampleSpace == nil {
		answer := priceFeed.LatestAnswer()
		if answer.Sign() < 0 {
			return nil, ErrVaultPriceFeedInvalidPrice
		}
		return (*uint256.Int)(answer), nil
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

func (pf *VaultPriceFeed) getAmmPrice(token string) *uint256.Int {
	if token == pf.BNB {
		return pf.getPairPrice(pf.BNBBUSD, true)
	}

	if token == pf.ETH {
		price0 := pf.getPairPrice(pf.BNBBUSD, true)
		price1 := pf.getPairPrice(pf.ETHBNB, true)

		return big256.MulDivDown(new(uint256.Int), price0, price1, PricePrecision)
	}

	if token == pf.BTC {
		price0 := pf.getPairPrice(pf.BNBBUSD, true)
		price1 := pf.getPairPrice(pf.BTCBNB, true)

		return big256.MulDivDown(new(uint256.Int), price0, price1, PricePrecision)
	}

	return big256.U0
}

func (pf *VaultPriceFeed) getAmmPriceV2(token string, maximise bool, primaryPrice *uint256.Int) *uint256.Int {
	ammPrice := pf.getAmmPrice(token)
	if ammPrice.IsZero() {
		return primaryPrice
	}

	diff := new(uint256.Int).Sub(ammPrice, primaryPrice)
	if diff.Mul(diff.Abs(diff), BasisPointsDivisor).Cmp(
		new(uint256.Int).Mul(primaryPrice, pf.SpreadThresholdBasisPoints)) < 0 {
		if pf.FavorPrimaryPrice {
			return primaryPrice
		}
		return ammPrice
	}

	if maximise && ammPrice.Gt(primaryPrice) {
		return ammPrice
	}

	if !maximise && ammPrice.Lt(primaryPrice) {
		return ammPrice
	}

	return primaryPrice
}

func (pf *VaultPriceFeed) getPairPrice(pair *PancakePair, divByReserve0 bool) *uint256.Int {
	reserve0, reserve1, _ := pair.GetReserves()

	if !divByReserve0 {
		reserve0, reserve1 = reserve1, reserve0
	}

	if reserve0.IsZero() {
		return big256.U0
	}

	price := new(uint256.Int).Mul(reserve1, PricePrecision)
	return price.Div(price, reserve0)
}

// mulBps returns price * factor / BasisPointsDivisor, failing where the contract's checked mul reverts.
func mulBps(price, factor *uint256.Int) (*uint256.Int, error) {
	res, overflow := new(uint256.Int).MulOverflow(price, factor)
	if overflow {
		return nil, ErrVaultPriceFeedInvalidPrice
	}
	return res.Div(res, BasisPointsDivisor), nil
}
