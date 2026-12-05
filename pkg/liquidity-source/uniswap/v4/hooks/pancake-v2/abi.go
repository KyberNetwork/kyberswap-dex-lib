package pancakev2

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	//go:embed abis/Hook.json
	hookABIBytes []byte
	//go:embed abis/Pair.json
	pairABIBytes []byte

	hookABI abi.ABI
	pairABI abi.ABI
)

func init() {
	for _, entry := range []struct {
		target *abi.ABI
		data   []byte
	}{
		{&hookABI, hookABIBytes},
		{&pairABI, pairABIBytes},
	} {
		parsed, err := abi.JSON(bytes.NewReader(entry.data))
		if err != nil {
			panic(err)
		}
		*entry.target = parsed
	}
}
