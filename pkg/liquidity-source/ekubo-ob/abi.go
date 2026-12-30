package ekuboob

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

const (
	methodLimitOrders     = "LIMIT_ORDERS"
	methodGetDepthInRange = "getDepthInRange"
)

var dataFetcherABI abi.ABI

func init() {
	var err error
	dataFetcherABI, err = abi.JSON(bytes.NewReader(limitOrdersDataFetcherABIJSON))
	if err != nil {
		panic(err)
	}
}
