package liquistatefun

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// Config wires the lister, the pool-factory decoder and the tracker. Historical discovery (start
// block, scan window) belongs to pool-service's backfill config driving
// poolfactory.FilterLogsBackfiller.
type Config struct {
	DexID   string              `json:"dexId"`
	ChainID valueobject.ChainID `json:"chainId"`
	// Factory is Liquistate's CoinFactory. It emits CoinCreated, lists every coin in allCoins and
	// holds the USD price oracle each curve reads to decide when it graduates.
	Factory string `json:"factory"`
	// NewPoolLimit caps how many coins one lister pass walks through allCoins.
	NewPoolLimit int `json:"newPoolLimit"`
}

var ErrInvalidConfig = errors.New("liquistate-fun: factory must be a non-zero address")

func (c *Config) validate() error {
	if c == nil || !common.IsHexAddress(c.Factory) || common.HexToAddress(c.Factory) == (common.Address{}) {
		return ErrInvalidConfig
	}
	return nil
}
