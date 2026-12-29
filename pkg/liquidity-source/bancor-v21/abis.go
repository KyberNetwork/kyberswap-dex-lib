package bancorv21

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	converterRegistryABI     abi.ABI
	converterABI             abi.ABI
	standardPoolConverterABI abi.ABI
)

var standardPoolConverterJSON = []byte(`[
	{"inputs":[],"name":"converterType","outputs":[{"type":"uint16"}],"stateMutability":"view","type":"function"},
	{"inputs":[],"name":"isActive","outputs":[{"type":"bool"}],"stateMutability":"view","type":"function"},
	{"inputs":[{"type":"address"}],"name":"reserveWeight","outputs":[{"type":"uint32"}],"stateMutability":"view","type":"function"}
]`)

func init() {
	builder := []struct {
		ABI  *abi.ABI
		data []byte
	}{
		{&converterRegistryABI, converterRegistryJson},
		{&converterABI, converterJson},
		{&standardPoolConverterABI, standardPoolConverterJSON},
	}

	for _, b := range builder {
		var err error
		*b.ABI, err = abi.JSON(bytes.NewReader(b.data))
		if err != nil {
			panic(err)
		}
	}
}
