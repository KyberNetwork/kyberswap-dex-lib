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

// validate checks that the factory address is set and well formed, and lowercases it. The lister also needs a
// positive NewPoolLimit, the size of each page of the factory's pairs.
func (c *Config) validate(lister bool) error {
	factory := common.HexToAddress(c.FactoryAddress)
	if !common.IsHexAddress(c.FactoryAddress) || factory == (common.Address{}) {
		return fmt.Errorf("%w: factoryAddress=%q", ErrInvalidConfig, c.FactoryAddress)
	}
	if lister && c.NewPoolLimit <= 0 {
		return fmt.Errorf("%w: newPoolLimit=%d", ErrInvalidConfig, c.NewPoolLimit)
	}
	c.FactoryAddress = hexutil.Encode(factory[:])
	return nil
}
