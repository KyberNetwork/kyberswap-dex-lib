package woofiavax

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

//go:embed abis/Hook.json
var hookABIJSON []byte

//go:embed abis/WooPP.json
var wooPPABIJSON []byte

var (
	hookABI  abi.ABI
	wooPPABI abi.ABI
)

func init() {
	for _, item := range []struct {
		dst  *abi.ABI
		data []byte
	}{
		{&hookABI, hookABIJSON},
		{&wooPPABI, wooPPABIJSON},
	} {
		parsed, err := abi.JSON(bytes.NewReader(item.data))
		if err != nil {
			panic(err)
		}
		*item.dst = parsed
	}
}
