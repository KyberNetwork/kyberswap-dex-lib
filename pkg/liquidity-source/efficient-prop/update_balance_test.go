package efficientprop

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// TestUpdateBalanceConsumesSwapInfoNeverRecomputes proves F2: UpdateBalance consumes the
// routed class from params.SwapInfo and never re-evaluates s.curves[in].routes(amountIn).
// When SwapInfo is absent on a credit listing, UpdateBalance takes the cautious choice
// (closing the pool's route key) rather than recomputing the class from the ladder.
func TestUpdateBalanceConsumesSwapInfoNeverRecomputes(t *testing.T) {
	newCreditSim := func() *PoolSimulator {
		p := creditPool(t, 2, nil)
		p.Reserves = entity.PoolReserves{"100000000000000000000", "7000000000"}
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		return sim
	}

	t.Run("missing SwapInfo on custody-sized credit fill closes pool key without recomputing ladder", func(t *testing.T) {
		a := newCreditSim()
		inv := sharedLimit(a)
		// 1e17 is inside custody (routes(1e17) == false). Without SwapInfo, UpdateBalance must NOT
		// recompute routes(amountIn); it must cautiously treat an unread SwapInfo on a credit
		// listing as routed and close poolKey to 0.
		a.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e17)},
			TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(300e6)},
			SwapLimitBig:   inv,
		})
		assert.Zero(t, inv.GetLimit(a.poolKey()).Sign(),
			"missing SwapInfo on a credit listing must close poolKey without recomputing the ladder")
	})

	t.Run("SwapInfo value overrides what ladder recomputation would answer", func(t *testing.T) {
		// Routed-sized amountIn (3e18, where routes(3e18) == true) with SwapInfo{Routed: false}:
		// must consume SwapInfo (take 1 off poolKey, not close it).
		a := newCreditSim()
		inv := sharedLimit(a)
		a.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(3e18)},
			TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(8991e6)},
			SwapInfo:       SwapInfo{Routed: false},
			SwapLimitBig:   inv,
		})
		want := new(big.Int).Sub(poolOpen, big.NewInt(1))
		assert.Equal(t, want, inv.GetLimit(a.poolKey()),
			"SwapInfo{Routed: false} must take 1 off poolKey even for a routed-sized input")

		// Custody-sized amountIn (1e17, where routes(1e17) == false) with *SwapInfo{Routed: true}:
		// must consume *SwapInfo and close poolKey to 0.
		b := newCreditSim()
		invB := sharedLimit(b)
		b.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e17)},
			TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(300e6)},
			SwapInfo:       &SwapInfo{Routed: true},
			SwapLimitBig:   invB,
		})
		assert.Zero(t, invB.GetLimit(b.poolKey()).Sign(),
			"*SwapInfo{Routed: true} must close poolKey even for a custody-sized input")
	})

	t.Run("altered ladder cannot change UpdateBalance outcome", func(t *testing.T) {
		a := newCreditSim()
		// Alter curve so recomputing routes(amountIn) would always answer false.
		a.curves[0].from = len(a.curves[0].x)
		inv := sharedLimit(a)
		a.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(3e18)},
			TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(8991e6)},
			SwapLimitBig:   inv,
		})
		assert.Zero(t, inv.GetLimit(a.poolKey()).Sign(),
			"altered curve must not affect UpdateBalance when SwapInfo is absent")
	})

	t.Run("non-credit listing without SwapInfo takes 1 off poolKey", func(t *testing.T) {
		sim := mustSim(t, simLadders())
		inv := sharedLimit(sim)
		sim.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e18)},
			TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(3000e6)},
			SwapLimitBig:   inv,
		})
		want := new(big.Int).Sub(poolOpen, big.NewInt(1))
		assert.Equal(t, want, inv.GetLimit(sim.poolKey()))
	})

	t.Run("fee-door route with missing SwapInfo closes pool key (L3)", func(t *testing.T) {
		p := simPool(t, simLadders(), 0)
		var ex Extra
		require.NoError(t, json.Unmarshal([]byte(p.Extra), &ex))
		ex.FeeDoor = "0x4444444444444444444444444444444444444401"
		ex.FeeDoorGas = testFeeDoorGas
		b, err := json.Marshal(ex)
		require.NoError(t, err)
		p.Extra = string(b)
		sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
		require.NoError(t, err)
		inv := sharedLimit(sim)
		sim.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: simWETH, Amount: big.NewInt(1e18)},
			TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(3000e6)},
			SwapLimitBig:   inv,
		})
		assert.Zero(t, inv.GetLimit(sim.poolKey()).Sign(),
			"missing SwapInfo on a fee-door route must close poolKey")
	})
}
