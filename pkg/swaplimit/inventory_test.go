package swaplimit

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// eagerInventory is the Inventory that copies the whole balance map on Clone. It is the reference for Inventory.
type eagerInventory struct {
	balance map[string]*uint256.Int
}

func (i *eagerInventory) Clone() *eagerInventory {
	return &eagerInventory{balance: maps.Clone(i.balance)}
}

func (i *eagerInventory) GetLimit(tokenAddress string) *uint256.Int {
	balance, ok := i.balance[tokenAddress]
	if !ok {
		return nil
	}
	return balance
}

func (i *eagerInventory) CheckLimit(tokenAddress string, amount *uint256.Int) error {
	balance, ok := i.balance[tokenAddress]
	if !ok {
		return pool.ErrTokenNotAvailable
	}
	if balance.Cmp(amount) < 0 {
		return pool.ErrNotEnoughInventory
	}
	return nil
}

func (i *eagerInventory) UpdateLimit(decreaseTokenAddress, increaseTokenAddress string,
	decreaseDelta, increaseDelta *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	decreasedTokenBalance, ok := i.balance[decreaseTokenAddress]
	if !ok {
		return new(uint256.Int), new(uint256.Int), pool.ErrTokenNotAvailable
	} else if decreasedTokenBalance.Cmp(decreaseDelta) < 0 {
		return new(uint256.Int), new(uint256.Int), pool.ErrNotEnoughInventory
	}

	decreasedTokenBalance = new(uint256.Int).Sub(decreasedTokenBalance, decreaseDelta)
	i.balance[decreaseTokenAddress] = decreasedTokenBalance

	increasedTokenBalance, ok := i.balance[increaseTokenAddress]
	if !ok {
		increasedTokenBalance = new(uint256.Int).Set(increaseDelta)
	} else {
		increasedTokenBalance = new(uint256.Int).Add(increasedTokenBalance, increaseDelta)
	}
	i.balance[increaseTokenAddress] = increasedTokenBalance

	return decreasedTokenBalance, increasedTokenBalance, nil
}

type checkLimiter interface {
	pool.SwapLimit
	CheckLimit(tokenAddress string, amount *uint256.Int) error
}

var inventoryKinds = map[string]func(balance map[string]*uint256.Int) checkLimiter{
	"Inventory": func(balance map[string]*uint256.Int) checkLimiter { return NewInventory("dex", balance) },
	"InventoryWithAllowedSenders": func(balance map[string]*uint256.Int) checkLimiter {
		return NewInventoryWithAllowedSenders("dex", balance, "sender")
	},
}

func newBalance(size int) map[string]*uint256.Int {
	balance := make(map[string]*uint256.Int, size)
	for i := range size {
		balance[fmt.Sprintf("token%d", i)] = uint256.NewInt(1000)
	}
	return balance
}

// A clone and its source must never see each other's updates, whichever of them updates first and however deep the
// tree of clones is. The reference gets that from full copies, so every node must match it after every step.
func TestInventory_MatchesEagerClone(t *testing.T) {
	t.Parallel()
	const held, known, steps, maxNodes = 5, 8, 300, 12 // token5 to token7 are missing at the start

	for kind, newInventory := range inventoryKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			for seed := range uint64(20) {
				rng := rand.New(rand.NewPCG(seed, 0))
				token := func() string { return fmt.Sprintf("token%d", rng.IntN(known)) }
				got := []checkLimiter{newInventory(newBalance(held))}
				want := []*eagerInventory{{balance: newBalance(held)}}

				for step := range steps {
					n := rng.IntN(len(got))
					msg := fmt.Sprintf("seed %d step %d node %d", seed, step, n)
					if rng.IntN(5) == 0 {
						clonedGot, clonedWant := got[n].Clone().(checkLimiter), want[n].Clone()
						require.IsType(t, got[n], clonedGot)
						require.Equal(t, got[n].GetExchange(), clonedGot.GetExchange())
						require.Equal(t, got[n].GetAllowedSenders(), clonedGot.GetAllowedSenders())
						if len(got) < maxNodes {
							got, want = append(got, clonedGot), append(want, clonedWant)
						} else { // replaces a random node, as a rollback does
							at := rng.IntN(len(got))
							got[at], want[at] = clonedGot, clonedWant
						}
					} else {
						dec, inc := token(), token() // can be the same token
						decDelta, incDelta := uint256.NewInt(rng.Uint64N(700)), uint256.NewInt(rng.Uint64N(500))
						gotDec, gotInc, gotErr := got[n].UpdateLimit(dec, inc, decDelta, incDelta)
						wantDec, wantInc, wantErr := want[n].UpdateLimit(dec, inc, decDelta, incDelta)
						require.Equal(t, wantErr, gotErr, msg)
						require.Zero(t, wantDec.Cmp(gotDec), msg)
						require.Zero(t, wantInc.Cmp(gotInc), msg)
					}

					amount := uint256.NewInt(rng.Uint64N(2000))
					for n := range got {
						for i := range known {
							key := fmt.Sprintf("token%d", i)
							gotLimit, wantLimit := got[n].GetLimit(key), want[n].GetLimit(key)
							if (gotLimit == nil) != (wantLimit == nil) ||
								gotLimit != nil && gotLimit.Cmp(wantLimit) != 0 {
								t.Fatalf("%s: GetLimit(%s) of node %d: got %s want %s", msg, key, n, gotLimit, wantLimit)
							}
							if gotErr, wantErr := got[n].CheckLimit(key, amount), want[n].CheckLimit(key, amount); gotErr != wantErr {
								t.Fatalf("%s: CheckLimit(%s) of node %d: got %v want %v", msg, key, n, gotErr, wantErr)
							}
						}
					}
				}
			}
		})
	}
}

// An inventory that was never cloned writes into the map of the caller. After a Clone that map is shared, so nobody
// writes to it.
func TestInventory_CallerMap(t *testing.T) {
	t.Parallel()
	for kind, newInventory := range inventoryKinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			balance := newBalance(2)
			inventory := newInventory(balance)
			_, _, err := inventory.UpdateLimit("token0", "token1", uint256.NewInt(1), uint256.NewInt(2))
			require.NoError(t, err)
			require.EqualValues(t, 999, balance["token0"].Uint64())
			require.EqualValues(t, 1002, balance["token1"].Uint64())

			before := maps.Clone(balance)
			cloned := inventory.Clone()
			for _, limit := range []pool.SwapLimit{inventory, cloned} {
				_, _, err = limit.UpdateLimit("token0", "token2", uint256.NewInt(1), uint256.NewInt(2))
				require.NoError(t, err)
			}
			require.Equal(t, before, balance)
		})
	}
}

func TestInventory_CloneAndUpdateDoNotCopyBalances(t *testing.T) {
	balance, one := newBalance(5000), uint256.NewInt(1)
	inventory := NewInventory("dex", balance)
	res := testing.Benchmark(func(b *testing.B) {
		for b.Loop() {
			_, _, _ = inventory.Clone().UpdateLimit("token0", "token1", one, one)
		}
	})
	require.Less(t, res.AllocedBytesPerOp(), int64(2000)) // a copy of 5000 balances takes over 200 kB

	cloned := inventory.Clone().(*Inventory)
	_, _, err := cloned.UpdateLimit("token0", "token1", uint256.NewInt(1001), one)
	require.ErrorIs(t, err, pool.ErrNotEnoughInventory)
	require.Nil(t, cloned.updated, "a failed update must not allocate")
}

// Route finding clones and reads one inventory from many goroutines, and each goroutine updates only its own clone.
// The inventory itself can be updated at the same time too. Run with -race.
func TestInventory_Concurrent(t *testing.T) {
	t.Parallel()
	for kind, newInventory := range inventoryKinds {
		for _, updateRoot := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/updateRoot=%t", kind, updateRoot), func(t *testing.T) {
				t.Parallel()
				const updates = 200
				one, root := uint256.NewInt(1), newInventory(newBalance(5))
				var wg sync.WaitGroup
				for range 8 {
					wg.Go(func() {
						for range 20 {
							cloned := root.Clone().(checkLimiter)
							start := new(uint256.Int).Set(cloned.GetLimit("token0"))
							for range updates {
								_ = root.GetLimit("token0")
								_ = root.CheckLimit("token1", one)
								if _, _, err := cloned.UpdateLimit("token0", "token1", one, one); err != nil {
									t.Error(err)
								}
								grandchild := cloned.Clone()
								_, _, _ = grandchild.UpdateLimit("token0", "token1", one, one)
							}
							if start.Sub(start, cloned.GetLimit("token0")).Uint64() != updates {
								t.Errorf("the clone lost updates or saw those of others: %s", start)
							}
						}
					})
				}
				if updateRoot {
					wg.Go(func() {
						for range updates {
							_, _, _ = root.UpdateLimit("token0", "token1", one, one)
						}
					})
				}
				wg.Wait()

				want := uint64(1000)
				if updateRoot {
					want -= updates
				}
				require.Equal(t, want, root.GetLimit("token0").Uint64())
			})
		}
	}
}

func BenchmarkInventory(b *testing.B) {
	one := uint256.NewInt(1)
	for _, size := range []int{3, 30, 5000} {
		balance := newBalance(size - 1)
		balance["other"] = one
		inventory := NewInventory("dex", balance)
		updated := inventory.Clone().(*Inventory)
		_, _, _ = updated.UpdateLimit("token0", "token1", one, one)
		for _, bench := range []struct {
			name string
			run  func()
		}{
			{"Clone", func() { _ = inventory.Clone() }},
			{"CloneUpdate", func() { _, _, _ = inventory.Clone().UpdateLimit("token0", "token1", one, one) }},
			{"GetLimit", func() { _ = inventory.GetLimit("token1") }},
			{"CheckLimit", func() { _ = inventory.CheckLimit("token1", one) }},
			{"UpdatedGetLimit", func() { _ = updated.GetLimit("token1") }},
			{"UpdatedCheckLimit", func() { _ = updated.CheckLimit("token1", one) }},
			{"UpdatedGetOtherLimit", func() { _ = updated.GetLimit("other") }}, // looks up both maps
		} {
			b.Run(fmt.Sprintf("%s/%d", bench.name, size), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					bench.run()
				}
			})
		}
	}
}
