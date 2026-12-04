package unipoolv3

import (
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/common"
)

// Config holds the deployment's addresses; none has a default.
type Config struct {
	DexID string `json:"dexID"`
	// FactoryAddress emits PairCreated for every pair.
	FactoryAddress string `json:"factoryAddress"`
	// BeaconAddress is the beacon every pair proxies through. A pair whose beacon serves other code than the one this
	// source ports is not quoted.
	BeaconAddress string `json:"beaconAddress"`
}

// validate checks that both addresses are set and well formed, and lowercases them.
func (c *Config) validate() error {
	for name, addr := range map[string]*string{"factoryAddress": &c.FactoryAddress, "beaconAddress": &c.BeaconAddress} {
		if !common.IsHexAddress(*addr) || common.HexToAddress(*addr) == (common.Address{}) {
			return fmt.Errorf("%w: %s=%q", ErrInvalidConfig, name, *addr)
		}
		*addr = strings.ToLower(*addr)
	}
	return nil
}
