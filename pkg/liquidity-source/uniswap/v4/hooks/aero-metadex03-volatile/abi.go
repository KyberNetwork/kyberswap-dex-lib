package aerometadex03volatile

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	//go:embed abis/Hook.json
	hookABIBytes []byte
	//go:embed abis/Pool.json
	poolABIBytes []byte
	//go:embed abis/Factory.json
	factoryABIBytes []byte

	hookABI    abi.ABI
	poolABI    abi.ABI
	factoryABI abi.ABI
)

func init() {
	for _, entry := range []struct {
		target *abi.ABI
		data   []byte
	}{
		{&hookABI, hookABIBytes},
		{&poolABI, poolABIBytes},
		{&factoryABI, factoryABIBytes},
	} {
		parsed, err := abi.JSON(bytes.NewReader(entry.data))
		if err != nil {
			panic(err)
		}
		*entry.target = parsed
	}
}
