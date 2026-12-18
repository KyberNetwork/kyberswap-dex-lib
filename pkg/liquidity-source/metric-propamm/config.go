package metricpropamm

import (
	"github.com/KyberNetwork/blockchain-toolkit/time/durationjson"
)

type Config struct {
	DexID   string `json:"dexID"`
	Chain   string `json:"chain"`
	ChainID int64  `json:"chainID"`

	// MaxAge is the maximum age of the pool data in seconds.
	// If the pool state is older than this (p.Timestamp + MaxAge < CurrentTime),
	// it will be considered stale and will not be used for trading.
	MaxAge int64 `json:"maxAge"`

	IsV2 bool `json:"isV2"`

	// QuoteBlockFromRPC stamps pool.BlockNumber with the chain head of the pause read made just before
	// the HTTP fetch, so fpv2 measures the pool at the fetch block. Enable only where Metric's oracle is
	// pushed continuously (base), not on Ethereum, where updates are conditional on builder blocks.
	QuoteBlockFromRPC bool `json:"quoteBlockFromRpc"`

	HTTPConfig HTTPConfig `json:"httpConfig"`
}

type HTTPConfig struct {
	BaseURL    string                `mapstructure:"baseUrl" json:"baseUrl,omitempty"`
	Timeout    durationjson.Duration `mapstructure:"timeout" json:"timeout"`
	RetryCount int                   `mapstructure:"retryCount" json:"retryCount,omitempty"`
	APIKey     string                `mapstructure:"apiKey" json:"apiKey"`
}
