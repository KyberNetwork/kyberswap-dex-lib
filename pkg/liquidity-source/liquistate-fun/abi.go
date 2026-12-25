package liquistatefun

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	// CurveABI is exported for aggregator-encoding: buy(recipient) and sell(tokenIn, recipient) are
	// packed against the same ABI the tracker reads with.
	CurveABI   abi.ABI
	factoryABI abi.ABI
	oracleABI  abi.ABI

	coinCreatedEvent abi.Event
)

func init() {
	for _, a := range []struct {
		out *abi.ABI
		raw []byte
	}{{&CurveABI, curveABIBytes}, {&factoryABI, factoryABIBytes}, {&oracleABI, oracleABIBytes}} {
		parsed, err := abi.JSON(bytes.NewReader(a.raw))
		if err != nil {
			panic(err)
		}
		*a.out = parsed
	}
	coinCreatedEvent = factoryABI.Events[factoryEventCoinCreated]
}
