package redemption

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	managerABI = mustABI(managerABIData)
	depsABI    = mustABI(depsABIData)
)

func mustABI(data []byte) abi.ABI {
	parsed, err := abi.JSON(bytes.NewReader(data))
	if err != nil {
		panic(err)
	}
	return parsed
}
