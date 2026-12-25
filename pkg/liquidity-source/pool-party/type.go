package poolparty

import (
	"github.com/holiman/uint256"
)

type MetaInfo struct {
	Exchange    string `mapstructure:"exchange"`
	BlockNumber uint64 `json:"blockNumber"`
}

type Metadata struct {
	LastCreatedAtTimestamp int      `json:"lastCreatedAtTimestamp"`
	LastPoolIds            []string `json:"lastPoolIds"`
}

type Extra struct {
	PoolStatus            string       `json:"poolStatus"`
	IsVisible             bool         `json:"isVisible"`
	BoostPriceBps         int          `json:"boostPriceBps"`
	RateToETH             *uint256.Int `json:"rateToETH"` // Rate between 1 src token to ETH
	PublicAmountAvailable *uint256.Int `json:"publicAmountAvailable"`
	Exchange              string       `json:"exchange"`
}

type SubgraphPool struct {
	ID                    string       `json:"id"`
	PoolAddress           string       `json:"poolAddress"`
	TokenAddress          string       `json:"tokenAddress"`
	TokenSymbol           string       `json:"tokenSymbol"`
	TokenDecimals         int          `json:"tokenDecimals"`
	IsVisible             bool         `json:"isVisible"`
	PoolStatus            string       `json:"poolStatus"`
	PublicAmountAvailable *uint256.Int `json:"publicAmountAvailable"`
	CreatedAtTimestamp    *uint256.Int `json:"createdAtTimestamp"`
}
