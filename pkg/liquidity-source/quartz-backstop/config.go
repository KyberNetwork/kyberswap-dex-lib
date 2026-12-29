package quartzbackstop

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

type Config struct {
	DexID string `json:"dexID"`
	// Registry is the QuartzBackstopRegistry; vaultOf(which) names one vault per queue.
	Registry string `json:"registry"`
}

func (c *Config) validate() error {
	a := common.HexToAddress(c.Registry)
	if !common.IsHexAddress(c.Registry) || a == (common.Address{}) {
		return fmt.Errorf("%w: registry=%q", ErrInvalidConfig, c.Registry)
	}
	c.Registry = hexutil.Encode(a[:])
	return nil
}
