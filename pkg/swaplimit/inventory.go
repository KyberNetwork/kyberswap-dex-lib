package swaplimit

import (
	"maps"
	"math/big"
	"sync"
	"sync/atomic"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// Inventory implement inventory-based Swap Limit for kyber-pmm, limit order, etc...
// key is any string, and the limit is its balance.
// The balances are stored WITHOUT decimals.
// DO NOT directly modify it but use UpdateLimit instead.
type Inventory struct {
	exchange string
	lock     *sync.RWMutex
	balance  map[string]*big.Int

	// Once shared is set, a clone also reads balance, so it is never written again. Updates go to updated, which
	// holds only the keys that differ from balance.
	shared  atomic.Bool
	updated map[string]*big.Int
}

// NewInventory creates a new Inventory.
func NewInventory(exchange string, balance map[string]*big.Int) *Inventory {
	return &Inventory{
		exchange: exchange,
		lock:     &sync.RWMutex{},
		balance:  balance,
	}
}

// Clone clones Inventory. Only guarantees that UpdateLimit of the original does not affect the clone.
// The clone shares the balance map, and copies only the keys that were updated since the first clone.
func (i *Inventory) Clone() pool.SwapLimit {
	cloned := NewInventory(i.exchange, nil)
	i.shareWith(cloned)
	return cloned
}

// shareWith shares the balances with a new clone. Clones of one Inventory run concurrently: they only need the read
// lock, which keeps out UpdateLimit.
func (i *Inventory) shareWith(cloned *Inventory) {
	i.lock.RLock()
	defer i.lock.RUnlock()

	if !i.shared.Load() { // store once, so that concurrent readers keep their cache line
		i.shared.Store(true)
	}
	cloned.shared.Store(true)
	cloned.balance = i.balance
	cloned.updated = maps.Clone(i.updated)
}

// getBalance must be called with the lock held.
func (i *Inventory) getBalance(tokenAddress string) (*big.Int, bool) {
	if balance, ok := i.updated[tokenAddress]; ok {
		return balance, true
	}
	balance, ok := i.balance[tokenAddress]
	return balance, ok
}

// GetExchange returns the exchange name.
func (i *Inventory) GetExchange() string {
	return i.exchange
}

// GetLimit returns the balance for the token in Inventory. Do not modify the result.
func (i *Inventory) GetLimit(tokenAddress string) *big.Int {
	i.lock.RLock()
	balance, ok := i.getBalance(tokenAddress)
	i.lock.RUnlock()
	if !ok {
		return nil
	}
	return balance
}

func (i *Inventory) GetSwapped() map[string]*big.Int {
	return nil
}

func (i *Inventory) GetAllowedSenders() string {
	return ""
}

// CheckLimit returns the balance for the token in Inventory. Do not modify the result.
func (i *Inventory) CheckLimit(tokenAddress string, amount *big.Int) error {
	i.lock.RLock()
	balance, ok := i.getBalance(tokenAddress)
	i.lock.RUnlock()
	if !ok {
		return pool.ErrTokenNotAvailable
	}
	if balance.Cmp(amount) < 0 {
		return pool.ErrNotEnoughInventory
	}
	return nil
}

// UpdateLimit updates the balances to reflect the inventory change of a swap. Creates a new *big.Int so as not to
// affect limits in a cloned Inventory. Note that the delta amounts are without decimals.
func (i *Inventory) UpdateLimit(decreaseTokenAddress, increaseTokenAddress string,
	decreaseDelta, increaseDelta *big.Int) (*big.Int, *big.Int, error) {
	i.lock.Lock()
	defer i.lock.Unlock()

	return i.updateLimit(decreaseTokenAddress, increaseTokenAddress, decreaseDelta, increaseDelta)
}

func (i *Inventory) updateLimit(decreaseTokenAddress, increaseTokenAddress string,
	decreaseDelta, increaseDelta *big.Int) (*big.Int, *big.Int, error) {
	decreasedTokenBalance, ok := i.getBalance(decreaseTokenAddress)
	if !ok {
		return bignumber.ZeroBI, bignumber.ZeroBI, pool.ErrTokenNotAvailable
	} else if decreasedTokenBalance.Cmp(decreaseDelta) < 0 {
		return bignumber.ZeroBI, bignumber.ZeroBI, pool.ErrNotEnoughInventory
	}

	balances := i.balance
	if i.shared.Load() {
		if i.updated == nil {
			i.updated = make(map[string]*big.Int)
		}
		balances = i.updated
	}

	decreasedTokenBalance = new(big.Int).Sub(decreasedTokenBalance, decreaseDelta)
	balances[decreaseTokenAddress] = decreasedTokenBalance

	increasedTokenBalance, ok := i.getBalance(increaseTokenAddress)
	if !ok {
		increasedTokenBalance = new(big.Int).Set(increaseDelta)
	} else {
		increasedTokenBalance = new(big.Int).Add(increasedTokenBalance, increaseDelta)
	}
	balances[increaseTokenAddress] = increasedTokenBalance

	return decreasedTokenBalance, increasedTokenBalance, nil
}
