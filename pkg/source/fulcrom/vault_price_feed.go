package fulcrom

import (
	"math/big"
)

type VaultPriceFeed struct {
	// getPrice(tokenAddress, false)
	MinPrices map[string]*big.Int `json:"minPrices"`
	// getPrice(tokenAddress, true)
	MaxPrices map[string]*big.Int `json:"maxPrices"`
}

func NewVaultPriceFeed() *VaultPriceFeed {
	return &VaultPriceFeed{
		MinPrices: make(map[string]*big.Int),
		MaxPrices: make(map[string]*big.Int),
	}
}

const (
	vaultPriceFeedMethodGetPrice = "getPrice"
)

func (pf *VaultPriceFeed) GetPrice(token string, maximise bool) (*big.Int, error) {
	prices := pf.MinPrices
	if maximise {
		prices = pf.MaxPrices
	}
	price, ok := prices[token]
	if !ok || price == nil {
		return nil, ErrVaultPriceFeedCouldNotFetchPrice
	}

	return new(big.Int).Set(price), nil
}
