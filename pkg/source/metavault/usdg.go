package metavault

import "github.com/holiman/uint256"

type USDM struct {
	Address     string       `json:"address"`
	TotalSupply *uint256.Int `json:"totalSupply"`
}

const (
	USDMMethodTotalSupply = "totalSupply"
)
