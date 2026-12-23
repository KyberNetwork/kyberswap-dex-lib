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
	// HTTPConfig points at the hosted API (https://api.limitorder.org/v1), used only to find order positions.
	HTTPConfig HTTPConfig `mapstructure:"http" json:"http"`
}

func (c *Config) validate() error {
	if !common.IsHexAddress(c.Core) || !common.IsHexAddress(c.Router) {
		return errors.New("native-ob: core and router addresses are required")
	}
	return nil
}
