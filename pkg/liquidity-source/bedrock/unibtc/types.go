package unibtc

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
)

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type PoolExtra struct {
	Paused           bool           `json:"paused"`
	TokensPaused     []bool         `json:"tokensPaused"`
	TokensAllowed    []bool         `json:"tokensAllowed"`
	Caps             []*uint256.Int `json:"caps"`
	ExchangeRateBase *uint256.Int   `json:"exchangeRateBase"`
	SupplyFeeder     common.Address `json:"supplyFeeder"`
	TokenUsedCaps    []*uint256.Int `json:"tokenUsedCaps"`
}

type Gas struct {
	Mint int64
}
