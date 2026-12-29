package nativeob

import (
	"errors"

	"github.com/KyberNetwork/blockchain-toolkit/time/durationjson"
	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type HTTPConfig struct {
	BaseURL string                `mapstructure:"base_url" json:"base_url,omitempty"`
	Timeout durationjson.Duration `mapstructure:"timeout" json:"timeout"`
}

type Config struct {
	DexID   string              `mapstructure:"dexID" json:"dexID,omitempty"`
	ChainID valueobject.ChainID `mapstructure:"chainID" json:"chainID,omitempty"`
	Core    string              `mapstructure:"core" json:"core,omitempty"`
	Router  string              `mapstructure:"router" json:"router,omitempty"`
	// StartBlock is the core contract's deploy block: order positions are read from its logs since then.
	StartBlock uint64 `mapstructure:"startBlock" json:"startBlock,omitempty"`
	// HTTP points at the hosted API (https://api.limitorder.org/v1), read once to seed a new pool; optional.
	HTTP HTTPConfig `mapstructure:"http" json:"http"`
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
