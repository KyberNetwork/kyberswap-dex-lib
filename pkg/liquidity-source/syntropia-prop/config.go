package syntropiaprop

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

type Config struct {
	DexID string `json:"dexID"`
	Pool  string `json:"pool"`
	Lens  string `json:"lens"`
	// Buffer is an optional extra margin: the bps of each lens output that is quoted, in (0, 10000).
	// Zero quotes the lens output as is; the simulator applies the pool's expiry decay itself.
	Buffer int64 `json:"buffer"`
}

func (c *Config) validate() error {
	for name, addr := range map[string]*string{"pool": &c.Pool, "lens": &c.Lens} {
		a := common.HexToAddress(*addr)
		if !common.IsHexAddress(*addr) || a == (common.Address{}) {
			return fmt.Errorf("%w: %s=%q", ErrInvalidConfig, name, *addr)
		}
		*addr = hexutil.Encode(a[:])
	}
	if c.Buffer < 0 || c.Buffer >= 10_000 {
		return fmt.Errorf("%w: buffer=%d, want bps in [0, 10000)", ErrInvalidConfig, c.Buffer)
	}
	if c.Buffer == 0 {
		c.Buffer = 10_000
	}
	return nil
}
