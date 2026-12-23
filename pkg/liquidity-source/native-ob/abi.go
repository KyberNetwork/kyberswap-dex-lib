package nativeob

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

//go:embed abi/olo.json
var oloBytes []byte

var oloABI abi.ABI

func init() {
	var err error
	if oloABI, err = abi.JSON(bytes.NewReader(oloBytes)); err != nil {
		panic(err)
	}
}
