package unipool

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

type Config struct {
	DexID          string `json:"dexID"`
	FactoryAddress string `json:"factoryAddress"`
	NewPoolLimit   int    `json:"newPoolLimit"`
}

// validate checks that the factory address is set and well formed, and lowercases it.
func (c *Config) validate() error {
	factory := common.HexToAddress(c.FactoryAddress)
	if !common.IsHexAddress(c.FactoryAddress) || factory == (common.Address{}) {
		return fmt.Errorf("%w: factoryAddress=%q", ErrInvalidConfig, c.FactoryAddress)
	}
	c.FactoryAddress = hexutil.Encode(factory[:])
	return nil
}
