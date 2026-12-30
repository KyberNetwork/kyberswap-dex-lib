package redemption

import (
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type Config struct {
	DexID   string              `json:"dexID"`
	ChainID valueobject.ChainID `json:"chainID"`
	// RedemptionManager is the EtherFiRedemptionManager; every other contract is read from it.
	RedemptionManager string `json:"redemptionManager"`
}

func (c *Config) validate() error {
	a := common.HexToAddress(c.RedemptionManager)
	if !common.IsHexAddress(c.RedemptionManager) || a == (common.Address{}) ||
		valueobject.WrappedNativeMap[c.ChainID] == "" {
		return fmt.Errorf("%w: redemptionManager=%q chainID=%d", ErrInvalidConfig, c.RedemptionManager, c.ChainID)
	}
	c.RedemptionManager = hexutil.Encode(a[:])
	return nil
}
