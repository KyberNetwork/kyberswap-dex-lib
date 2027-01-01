package spirehypercoreprop

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/samber/lo"
)

//go:embed abi/HyperCorePropPool.json
var poolABIJson []byte

var (
	poolABI = lo.Must(abi.JSON(bytes.NewReader(poolABIJson)))
	// spotPxABI calls a precompile that takes no selector: the unnamed method packs the constructor inputs.
	spotPxABI = lo.Must(abi.JSON(bytes.NewReader([]byte(`[
		{"type":"constructor","inputs":[{"name":"index","type":"uint32"}]},
		{"type":"function","name":"","outputs":[{"name":"px","type":"uint64"}],"stateMutability":"view"}
	]`))))
)
