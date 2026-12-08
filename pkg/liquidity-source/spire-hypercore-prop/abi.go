package spirehypercoreprop

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/samber/lo"
)

//go:embed abi/HyperCorePropPool.json
var poolABIJson []byte

var poolABI = lo.Must(abi.JSON(bytes.NewReader(poolABIJson)))
