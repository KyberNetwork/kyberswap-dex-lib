package uniswaplo

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

const (
	selTokenIn  = "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"
	selTokenOut = "0xdac17f958d2ee523a2206206994597c13d831ec7"
	selPool     = "0xpool"
)

// newSelectionSim builds a pool whose takeToken0 orders are {hash, swapper, making(out), taking(in)}.
func newSelectionSim(t *testing.T, orders [][4]string) *PoolSimulator {
	extra := Extra{}
	for _, o := range orders {
		extra.TakeToken0Orders = append(extra.TakeToken0Orders, &DutchOrder{
			OrderHash:   o[0],
			OrderStatus: OpenOrderStatus,
			Swapper:     common.HexToAddress(o[1]),
			Input:       Input{Token: common.HexToAddress(selTokenOut), StartAmount: uint256.MustFromDecimal(o[2])},
			Outputs:     []Output{{Token: common.HexToAddress(selTokenIn), StartAmount: uint256.MustFromDecimal(o[3])}},
		})
	}
	p, err := NewPoolSimulator(entity.Pool{
		Address:     selPool,
		Tokens:      []*entity.PoolToken{{Address: selTokenIn}, {Address: selTokenOut}},
		Reserves:    entity.PoolReserves{"0", "0"},
		StaticExtra: `{"token0":"` + selTokenIn + `","token1":"` + selTokenOut + `"}`,
		Extra:       marshalPoolExtra(&extra),
	})
	require.NoError(t, err)
	return p
}

func calcWithSelection(p *PoolSimulator, amountIn int64, limit pool.SwapLimit) (*pool.CalcAmountOutResult, error) {
	return p.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: selTokenIn, Amount: big.NewInt(amountIn)},
		TokenOut:      selTokenOut,
		Limit:         limit,
	})
}

func filledHashes(res *pool.CalcAmountOutResult) []string {
	var hashes []string
	for _, o := range res.SwapInfo.(SwapInfo).FilledOrders {
		hashes = append(hashes, o.OrderHash)
	}
	return hashes
}

func TestPoolSimulator_CalcAmountOut_OrderSelection(t *testing.T) {
	// greedy takes 1 then skips 2 (too big) -> out 100; the selection {2,3} uses the full 3000 for out 260
	orders := [][4]string{
		{"1", "0x1", "100", "1000"},
		{"2", "0x2", "200", "2000"},
		{"3", "0x3", "60", "1000"},
		{"4", "0x2", "90", "1000"}, // same swapper as 2
	}
	sel := func(ids ...string) pool.SwapLimit {
		return swaplimit.NewOrderSelection("uniswap-lo", map[string][]string{selPool: ids})
	}

	t.Run("greedy without selection", func(t *testing.T) {
		res, err := calcWithSelection(newSelectionSim(t, orders), 3000, nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"1", "2"}, filledHashes(res))
	})

	t.Run("greedy for pools absent from selection", func(t *testing.T) {
		other := swaplimit.NewOrderSelection("uniswap-lo", map[string][]string{"0xother": {"3"}})
		res, err := calcWithSelection(newSelectionSim(t, orders), 3000, other)
		require.NoError(t, err)
		assert.Equal(t, []string{"1", "2"}, filledHashes(res))
	})

	t.Run("fills exactly the selected orders", func(t *testing.T) {
		res, err := calcWithSelection(newSelectionSim(t, orders), 3000, sel("2", "3"))
		require.NoError(t, err)
		assert.Equal(t, []string{"2", "3"}, filledHashes(res))
		assert.Equal(t, "260", res.TokenAmountOut.Amount.String())
		assert.Equal(t, "0", res.RemainingTokenAmountIn.Amount.String())
		assert.True(t, res.SwapInfo.(SwapInfo).IsAmountInFulfilled)
		assert.Equal(t, int64(BaseGas+2*GasPerOrderExecutor), res.Gas)
	})

	for _, tc := range []struct {
		name string
		ids  []string
		err  error
	}{
		{"empty selection", nil, ErrCannotFulfillAmountIn},
		{"unknown order", []string{"9"}, ErrInvalidOrderSelection},
		{"duplicate order", []string{"3", "3"}, ErrInvalidOrderSelection},
		{"same swapper twice", []string{"2", "4"}, ErrInvalidOrderSelection},
		{"takes more than amountIn", []string{"1", "2", "3"}, ErrInvalidOrderSelection},
		{"takes less than amountIn", []string{"3"}, ErrInvalidOrderSelection},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := calcWithSelection(newSelectionSim(t, orders), 3000, sel(tc.ids...))
			assert.ErrorIs(t, err, tc.err)
		})
	}

	t.Run("filled order rejected after UpdateBalance", func(t *testing.T) {
		p := newSelectionSim(t, orders)
		res, err := calcWithSelection(p, 3000, sel("2", "3"))
		require.NoError(t, err)
		p.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: res.SwapInfo})

		assert.Equal(t, []string{"1", "4"}, lo.Map(p.GetOrders(selTokenIn), func(o *DutchOrder, _ int) string {
			return o.OrderHash
		}))
		assert.Empty(t, p.GetOrders(selTokenOut))
		_, err = calcWithSelection(p, 1000, sel("3"))
		assert.ErrorIs(t, err, ErrInvalidOrderSelection)
		res, err = calcWithSelection(p, 1000, sel("1"))
		require.NoError(t, err, fmt.Sprint(err))
		assert.Equal(t, "100", res.TokenAmountOut.Amount.String())
	})
}
