package monolith

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	lenderABI abi.ABI
	sUsdsABI  abi.ABI
	sparkABI  abi.ABI
	psmABI    abi.ABI
)

func init() {
	for _, b := range []struct {
		abi  *abi.ABI
		data []byte
	}{{&lenderABI, lenderBytes}, {&sUsdsABI, sUsdsBytes}, {&sparkABI, sparkVaultBytes}, {&psmABI, litePsmBytes}} {
		var err error
		if *b.abi, err = abi.JSON(bytes.NewReader(b.data)); err != nil {
			panic(err)
		}
	}
}
