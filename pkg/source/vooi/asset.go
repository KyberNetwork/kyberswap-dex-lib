package vooi

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type Asset struct {
	Cash        *uint256.Int   `json:"cash"`
	Liability   *uint256.Int   `json:"liability"`
	MaxSupply   *uint256.Int   `json:"maxSupply"`
	TotalSupply *uint256.Int   `json:"totalSupply"`
	Decimals    uint8          `json:"decimals"`
	Token       common.Address `json:"token"`
	Active      bool           `json:"active"`
}
