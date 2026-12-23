package nativeob

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type Config struct {
	DexID   string              `mapstructure:"dexID" json:"dexID,omitempty"`
	ChainID valueobject.ChainID `mapstructure:"chainID" json:"chainID,omitempty"`
	Core    string              `mapstructure:"core" json:"core,omitempty"`
	Router  string              `mapstructure:"router" json:"router,omitempty"`
	// StartBlock is the core contract's deploy block: order positions are read from its logs since then.
	StartBlock uint64 `mapstructure:"startBlock" json:"startBlock,omitempty"`
	// FlipFactory is the FlipStrategyFactory whose pairs' pending flips are quoted; none are without it.
	FlipFactory string `mapstructure:"flipFactory" json:"flipFactory,omitempty"`
	// LogRange bounds the blocks of one eth_getLogs, 5,000 by default.
	LogRange uint64 `mapstructure:"logRange" json:"logRange,omitempty"`
}

func (c *Config) validate() error {
	if !common.IsHexAddress(c.Core) || !common.IsHexAddress(c.Router) {
		return errors.New("native-ob: core and router addresses are required")
	}
	return nil
}
