package swaplimit

import (
	"math/big"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// OrderSelection is a SwapLimit that tells order-book simulators which orders each pool must
// fill (see pool.OrderSelector). Pools absent from the map keep their default fill logic.
// It carries no amount limit; fills are tracked by the simulators' own UpdateBalance.
type OrderSelection struct {
	exchange string
	orders   map[string][]string // pool address -> order ids
}

// NewOrderSelection creates an OrderSelection. orders must not be mutated afterwards.
func NewOrderSelection(exchange string, orders map[string][]string) *OrderSelection {
	return &OrderSelection{exchange: exchange, orders: orders}
}

// Clone returns l itself: OrderSelection is read-only.
func (l *OrderSelection) Clone() pool.SwapLimit {
	return l
}

func (l *OrderSelection) GetExchange() string {
	return l.exchange
}

func (l *OrderSelection) GetLimit(_ string) *big.Int {
	return nil
}

func (l *OrderSelection) GetSwapped() map[string]*big.Int {
	return nil
}

func (l *OrderSelection) GetAllowedSenders() string {
	return ""
}

func (l *OrderSelection) UpdateLimit(_, _ string, _, _ *big.Int) (*big.Int, *big.Int, error) {
	return nil, nil, nil
}

// SelectedOrders implements pool.OrderSelector.
func (l *OrderSelection) SelectedOrders(poolAddress string) ([]string, bool) {
	ids, ok := l.orders[poolAddress]
	return ids, ok
}
