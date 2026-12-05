package swaplimit

import (
	"math/big"
	"sync"
	"testing"
)

func TestInventoryCloneDuringUpdates(t *testing.T) {
	inventory := NewInventory("test", map[string]*big.Int{"a": big.NewInt(1000), "b": big.NewInt(1000)})
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 1000 {
			if _, _, err := inventory.UpdateLimit("a", "b", big.NewInt(1), big.NewInt(1)); err != nil {
				t.Error(err)
				return
			}
			if _, _, err := inventory.UpdateLimit("b", "a", big.NewInt(1), big.NewInt(1)); err != nil {
				t.Error(err)
				return
			}
		}
	})
	for range 1000 {
		clone := inventory.Clone()
		total := new(big.Int).Add(clone.GetLimit("a"), clone.GetLimit("b"))
		if total.Cmp(big.NewInt(2000)) != 0 {
			t.Errorf("inconsistent snapshot total: %s", total)
		}
	}
	wg.Wait()
}
