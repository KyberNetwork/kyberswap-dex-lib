package smardex

import (
	"fmt"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The chain reverts on these inputs; unchecked math used to wrap and still quote them.
func TestCalcAmtOut_HugeInputErrors(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		static, tokenIn, tokenOut string
		bits                      uint
	}{
		{``, "a", "b", 201},
		{``, "b", "a", 201},
	} {
		sim, err := NewPoolSimulator(entity.Pool{
			Reserves:    []string{"1000000000000000000000000", "1000000000000"},
			Tokens:      []*entity.PoolToken{{Address: "a", Decimals: 18}, {Address: "b", Decimals: 6}},
			SwapFee:     0.003,
			Extra:       `{"pairFee":{"feesLP":"500","feesPool":"200","feesBase":"1000000"},"fictiveReserve":{"fictiveReserve0":"500000000000000000000000","fictiveReserve1":"500000000000"},"priceAverage":{"priceAverage0":"500000000000000000000000","priceAverage1":"500000000000","priceAverageLastTimestamp":"0"},"feeToAmount":{"fees0":"0","fees1":"0"}}`,
			StaticExtra: c.static,
		})
		require.NoError(t, err)
		amountIn := new(uint256.Int).Lsh(uint256.NewInt(1), c.bits)
		_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: c.tokenIn, Amount: *amountIn.AddUint64(amountIn, 1000000007)},
			TokenOut:      c.tokenOut,
		})
		assert.Error(t, err, "%s %s 2^%d", c.static, c.tokenIn, c.bits)
	}
}

// The pair casts fictive reserves and price average to uint128 and feeToAmount to uint104, and reverts above.
func TestCalcAmtOut_NarrowCasts(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		feeOff       bool
		priceAverage string // priceAverage1, read as is within the same second
		bits         uint
		ok           bool
	}{
		"fee fits uint104":          {bits: 116, ok: true},
		"fee above uint104":         {bits: 117},
		"fictive fits uint128":      {feeOff: true, bits: 127, ok: true},
		"fictive above uint128":     {feeOff: true, bits: 130},
		"price average above 2^128": {priceAverage: "340282366920938463463374607431768211456", bits: 20},
	} {
		priceAverage, timestamp := "500000000000", "0"
		if c.priceAverage != "" {
			priceAverage, timestamp = c.priceAverage, "1700000000"
		}
		sim, err := NewPoolSimulator(entity.Pool{
			Reserves: []string{"1000000000000000000000000", "1000000000000"},
			Tokens:   []*entity.PoolToken{{Address: "a"}, {Address: "b"}},
			Extra: fmt.Sprintf(`{"pairFee":{"feesLP":"500","feesPool":"200","feesBase":"1000000"},"fictiveReserve":{"fictiveReserve0":"500000000000000000000000","fictiveReserve1":"500000000000"},"priceAverage":{"priceAverage0":"500000000000000000000000","priceAverage1":"%s","priceAverageLastTimestamp":"%s"},"feeToAmount":{"fees0":"0","fees1":"0"},"FeeOff":%t}`,
				priceAverage, timestamp, c.feeOff),
		})
		require.NoError(t, err)
		if c.priceAverage != "" {
			// same second as the last update: the stored average is used as is
			sim.PriceAverage.PriceAverageLastTimestamp.SetUint64(uint64(now().Unix()))
		}
		_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: "a", Amount: *new(uint256.Int).Lsh(uint256.NewInt(1), c.bits)},
			TokenOut:      "b",
		})
		if c.ok {
			assert.NoError(t, err, name)
		} else {
			assert.ErrorIs(t, err, ErrOverflow, name)
		}
	}
}
