package rseth

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type PoolExtra struct {
	MinAmountToDeposit  *uint256.Int            `json:"minAmountToDeposit"`
	TotalDepositByAsset map[string]*uint256.Int `json:"totalDepositByAsset"`
	DepositLimitByAsset map[string]*uint256.Int `json:"depositLimitByAsset"`
	PriceByAsset        map[string]*uint256.Int `json:"priceByAsset"`
	RSETHPrice          *uint256.Int            `json:"rsETHPrice"`

	supportedTokens []*entity.PoolToken
}
