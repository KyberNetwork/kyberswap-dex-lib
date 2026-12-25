package firstintentprop

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type Config struct {
	DexID   string              `json:"dexID"`
	ChainID valueobject.ChainID `json:"chainId"`
	// PriceSource holds the price of every pair and lists the pairs.
	PriceSource string `json:"priceSource"`
	// KyberExecutor is the contract that calls swapExactIn: a pair admits its callers by address and
	// may price each with a markup of its own.
	KyberExecutor string `json:"kyberExecutor"`
}

func (c *Config) validate() error {
	for name, addr := range map[string]*string{"priceSource": &c.PriceSource, "kyberExecutor": &c.KyberExecutor} {
		a := common.HexToAddress(*addr)
		if !common.IsHexAddress(*addr) || a == (common.Address{}) {
			return fmt.Errorf("%w: %s=%q", ErrInvalidConfig, name, *addr)
		}
		*addr = hexutil.Encode(a[:])
	}
	return nil
}
