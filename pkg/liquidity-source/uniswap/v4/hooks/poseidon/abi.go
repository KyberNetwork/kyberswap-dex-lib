package poseidon

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/samber/lo"
)

// poseidonABI merges the hook's views (configs, samples, cutBps, treasury, coreRead, quoteFee) with the
// ICoreRead reads it makes (markPx, depth), whose results the hook decodes as uint256.
var poseidonABI = lo.Must(abi.JSON(bytes.NewReader(poseidonABIJson)))
