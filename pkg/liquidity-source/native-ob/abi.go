package nativeob

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

//go:embed abi/olo.json
var oloBytes []byte

// a variable initializer, not init(): the topic lists of events.go are variables built from it
var oloABI = func() abi.ABI {
	parsed, err := abi.JSON(bytes.NewReader(oloBytes))
	if err != nil {
		panic(err)
	}
	return parsed
}()
