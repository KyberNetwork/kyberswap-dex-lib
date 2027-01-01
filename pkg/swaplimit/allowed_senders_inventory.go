package swaplimit

import (
	"sync"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type InventoryWithAllowedSenders struct {
	Inventory
	AllowedSenders string
}

func NewInventoryWithAllowedSenders(
	exchange string,
	balance map[string]*uint256.Int,
	allowedSenders string,
) *InventoryWithAllowedSenders {
	return &InventoryWithAllowedSenders{
		exchange:       exchange,
		lock:           &sync.RWMutex{},
		balance:        balance,
		AllowedSenders: allowedSenders,
	}
}

func (i *InventoryWithAllowedSenders) GetAllowedSenders() string {
	return i.AllowedSenders
}

func (i *InventoryWithAllowedSenders) Clone() pool.SwapLimit {
	cloned := NewInventoryWithAllowedSenders(i.exchange, nil, i.AllowedSenders)
	i.shareWith(&cloned.Inventory)
	return cloned
}
