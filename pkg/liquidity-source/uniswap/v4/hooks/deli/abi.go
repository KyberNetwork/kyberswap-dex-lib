package deli

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	constantProductABI abi.ABI
	deliHookABI        abi.ABI
)

func init() {
	builder := []struct {
		ABI  *abi.ABI
		data []byte
	}{
		{&constantProductABI, constantProductABIJson},
		{&deliHookABI, deliHookABIJson},
	}

	for _, b := range builder {
		var err error
		*b.ABI, err = abi.JSON(bytes.NewReader(b.data))
		if err != nil {
			panic(err)
		}
	}
}
