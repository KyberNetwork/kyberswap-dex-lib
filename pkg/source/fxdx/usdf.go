package fxdx

import "github.com/holiman/uint256"

type USDF struct {
	Address     string       `json:"address"`
	TotalSupply *uint256.Int `json:"totalSupply"`
}

const (
	usdfMethodTotalSupply = "totalSupply"
)
