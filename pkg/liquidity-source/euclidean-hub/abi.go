package euclideanhub

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var lensABI abi.ABI

func init() {
	var err error
	lensABI, err = abi.JSON(bytes.NewReader(lensABIBytes))
	if err != nil {
		panic(err)
	}
}
