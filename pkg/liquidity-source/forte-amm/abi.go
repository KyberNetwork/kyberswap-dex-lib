package forteamm

import (
	"bytes"
	_ "embed"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
)

//go:embed abis/Pool.json
var poolABIBytes []byte

//go:embed abis/Factory.json
var factoryABIBytes []byte

//go:embed abis/ERC20.json
var erc20ABIBytes []byte

var (
	poolABI, factoryABI, erc20ABI abi.ABI
	poolCreatedTopic              common.Hash
)

func init() {
	for _, b := range []struct {
		a *abi.ABI
		d []byte
	}{{&poolABI, poolABIBytes}, {&factoryABI, factoryABIBytes}, {&erc20ABI, erc20ABIBytes}} {
		var err error
		if *b.a, err = abi.JSON(bytes.NewReader(b.d)); err != nil {
			panic(err)
		}
	}
	poolCreatedTopic = factoryABI.Events[eventPoolCreated].ID
}
