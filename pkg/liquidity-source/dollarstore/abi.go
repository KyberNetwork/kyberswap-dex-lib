package dollarstore

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

//go:embed abis/DollarStore.json
var abiBytes []byte

var dollarStoreABI abi.ABI

func init() {
	var err error
	if dollarStoreABI, err = abi.JSON(bytes.NewReader(abiBytes)); err != nil {
		panic(err)
	}
}
