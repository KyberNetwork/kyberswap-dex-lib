package integral

import (
	"bytes"

	"github.com/ethereum/go-ethereum/accounts/abi"
)

var (
	factoryABI      abi.ABI
	poolV10ABI      abi.ABI
	poolV12ABI      abi.ABI
	basePluginV2ABI abi.ABI
	ticklensABI     abi.ABI
)

func init() {
	builder := []struct {
		ABI  *abi.ABI
		data []byte
	}{
		{&factoryABI, algebraFactoryJson},
		{&poolV10ABI, poolV10Json},
		{&poolV12ABI, poolV12Json},
		{&basePluginV2ABI, basePluginV2Json},
		{&ticklensABI, ticklenJson},
	}

	for _, b := range builder {
		var err error
		*b.ABI, err = abi.JSON(bytes.NewReader(b.data))
		if err != nil {
			panic(err)
		}
	}
}
