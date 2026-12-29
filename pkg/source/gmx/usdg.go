package gmx

import (
	"github.com/holiman/uint256"
)

type USDG struct {
	Address     string       `json:"address"`
	TotalSupply *uint256.Int `json:"totalSupply"`
}

const (
	usdgMethodTotalSupply = "totalSupply"
)
