package clearv2

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
)

var (
	clearABI abi.ABI

	// newReserveEventHash is the topic0 of ClearReserveFactory.NewClearReserve.
	newReserveEventHash common.Hash
)

func init() {
	var err error
	if clearABI, err = abi.JSON(bytes.NewReader(clearABIBytes)); err != nil {
		panic(err)
	}
	newReserveEventHash = clearABI.Events["NewClearReserve"].ID
}
