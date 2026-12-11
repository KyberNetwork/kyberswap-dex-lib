package refprice

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/samber/lo"
)

var (
	hookABI     = mustABI(hookABIJson)
	externalABI = mustABI(externalABIJson)
)

func mustABI(b []byte) abi.ABI { return lo.Must(abi.JSON(bytes.NewReader(b))) }
