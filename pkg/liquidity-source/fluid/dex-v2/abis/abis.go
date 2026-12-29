package abis

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	DexV2ABI     abi.ABI
	LiquidityABI abi.ABI
	ResolverABI  abi.ABI
)

func init() {
	builder := []struct {
		ABI  *abi.ABI
		data []byte
	}{
		{&DexV2ABI, dexV2Json},
		{&LiquidityABI, liquidityJson},
		{&ResolverABI, resolverJson},
	}

	for _, b := range builder {
		var err error
		*b.ABI, err = abi.JSON(bytes.NewReader(b.data))
		if err != nil {
			panic(err)
		}
	}
}
