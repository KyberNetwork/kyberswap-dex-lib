package swapbasedperp

import "github.com/holiman/uint256"

type USDB struct {
	Address     string       `json:"address"`
	TotalSupply *uint256.Int `json:"totalSupply"`
}

const (
	usdbMethodTotalSupply = "totalSupply"
)
