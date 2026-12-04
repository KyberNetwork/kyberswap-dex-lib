package unipoolv3

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var factoryABI abi.ABI

func init() {
	parsed, err := abi.JSON(bytes.NewReader(factoryABIJson))
	if err != nil {
		panic(err)
	}
	factoryABI = parsed
}
