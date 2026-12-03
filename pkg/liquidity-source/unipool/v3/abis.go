package unipoolv3

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

//go:embed abis/UniPoolFactory.json
var factoryABIJson []byte

var factoryABI abi.ABI

func init() {
	parsed, err := abi.JSON(bytes.NewReader(factoryABIJson))
	if err != nil {
		panic(err)
	}
	factoryABI = parsed
}
