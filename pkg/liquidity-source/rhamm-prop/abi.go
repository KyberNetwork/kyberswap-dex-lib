package rhammprop

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var vaultABI abi.ABI

func init() {
	parsed, err := abi.JSON(bytes.NewReader(abiJSON))
	if err != nil {
		panic(err)
	}
	vaultABI = parsed
}
