package deli

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/int256"

	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGaugePoke(t *testing.T) {
	t.Parallel()
	tick := func(index int, net int64) gaugeTick { return gaugeTick{index, int256.NewInt(net)} }
	maxUint128 := new(uint256.Int).SubUint64(new(uint256.Int).Lsh(uint256.NewInt(1), 128), 1)
	lo, hi := -100, 100
	for name, c := range map[string]struct {
		gauge   gaugeState
		price   gaugePrice
		want    int64
		wantErr error
	}{
		"no ticks": {gaugeState{Liquidity: uint256.NewInt(5)}, gaugePrice{tick: -50}, 5, nil},
		"left crosses the current tick": {gaugeState{Liquidity: uint256.NewInt(5), Ticks: []gaugeTick{tick(0, 5)}},
			gaugePrice{tick: -1}, 0, nil},
		"left stops above a tick": {gaugeState{Liquidity: uint256.NewInt(5), Ticks: []gaugeTick{tick(-10, 5)}},
			gaugePrice{tick: -10}, 5, nil},
		"left onto exactly a tick crosses it": {gaugeState{Liquidity: uint256.NewInt(5), Ticks: []gaugeTick{tick(-10, 5)}},
			gaugePrice{tick: -10, onPrice: true}, 0, nil},
		"same tick moves nothing, even on its price": {gaugeState{Liquidity: uint256.NewInt(1), Ticks: []gaugeTick{tick(0, 5)}},
			gaugePrice{tick: 0, onPrice: true}, 1, nil},
		"right skips the current tick": {gaugeState{Liquidity: uint256.NewInt(5), Ticks: []gaugeTick{tick(0, 9), tick(10, -5)}},
			gaugePrice{tick: 10}, 0, nil},
		"right stops below a tick": {gaugeState{Liquidity: uint256.NewInt(5), Ticks: []gaugeTick{tick(10, -9)}},
			gaugePrice{tick: 9}, 5, nil},
		"left underflow": {gaugeState{Liquidity: uint256.NewInt(4), Ticks: []gaugeTick{tick(-10, 5)}},
			gaugePrice{tick: -11}, 0, ErrGaugeLiquidity},
		"right underflow": {gaugeState{Liquidity: uint256.NewInt(4), Ticks: []gaugeTick{tick(10, -5)}},
			gaugePrice{tick: 10}, 0, ErrGaugeLiquidity},
		"a later tick makes up for an underflow": {
			gaugeState{Liquidity: uint256.NewInt(4), Ticks: []gaugeTick{tick(-20, -3), tick(-10, 5)}},
			gaugePrice{tick: -21}, 2, nil},
		"overflow": {gaugeState{Liquidity: maxUint128, Ticks: []gaugeTick{tick(10, 1)}},
			gaugePrice{tick: 10}, 0, ErrGaugeLiquidity},
		"fresh gauge only takes the tick": {
			gaugeState{Liquidity: uint256.NewInt(0), Fresh: true, Ticks: []gaugeTick{tick(10, -5)}},
			gaugePrice{tick: 20}, 0, nil},
		"within the read ticks": {gaugeState{Liquidity: uint256.NewInt(5), Lo: &lo, Hi: &hi}, gaugePrice{tick: 99}, 5, nil},
		"right past the read ticks": {gaugeState{Liquidity: uint256.NewInt(5), Lo: &lo, Hi: &hi},
			gaugePrice{tick: 100}, 0, ErrGaugeUnknown},
		"left to the lowest read tick": {gaugeState{Liquidity: uint256.NewInt(5), Lo: &lo, Hi: &hi},
			gaugePrice{tick: -101}, 5, nil},
		"left past the read ticks": {gaugeState{Liquidity: uint256.NewInt(5), Lo: &lo, Hi: &hi},
			gaugePrice{tick: -101, onPrice: true}, 0, ErrGaugeUnknown},
	} {
		before := c.gauge.Liquidity.String()
		got, err := c.gauge.poke(c.price)
		assert.Equal(t, before, c.gauge.Liquidity.String(), "%s: poke wrote to its receiver", name)
		if c.wantErr != nil {
			assert.ErrorIs(t, err, c.wantErr, name)
			continue
		}
		if assert.NoError(t, err, name) {
			assert.Equal(t, big.NewInt(c.want).String(), got.Liquidity.String(), name)
			assert.Equal(t, c.price.tick, got.Tick, name)
			assert.False(t, got.Fresh, name)
		}
	}
}

func TestNewGaugePrice(t *testing.T) {
	t.Parallel()
	for _, tick := range []int{-276420, -1, 0, 60, 887271} {
		var sqrtPrice uint256.Int
		require.NoError(t, v3Utils.GetSqrtRatioAtTickV2(tick, &sqrtPrice))
		got, err := newGaugePrice(&sqrtPrice)
		require.NoError(t, err)
		assert.Equal(t, gaugePrice{tick: tick, onPrice: true}, got)
		got, err = newGaugePrice(new(uint256.Int).AddUint64(&sqrtPrice, 1))
		require.NoError(t, err)
		assert.Equal(t, gaugePrice{tick: tick}, got)
		got, err = newGaugePrice(new(uint256.Int).SubUint64(&sqrtPrice, 1))
		require.NoError(t, err)
		assert.Equal(t, gaugePrice{tick: tick - 1}, got)
	}
	_, err := newGaugePrice(new(uint256.Int))
	assert.Error(t, err)
}

func TestGaugesPoke(t *testing.T) {
	t.Parallel()
	ticks := []gaugeTick{{Index: -10, Net: int256.NewInt(5)}}
	before := gauges{{Liquidity: uint256.NewInt(5), Ticks: ticks}, {Liquidity: uint256.NewInt(6), Ticks: ticks}}
	var sqrtPrice uint256.Int
	require.NoError(t, v3Utils.GetSqrtRatioAtTickV2(-20, &sqrtPrice))
	after, err := before.poke(&sqrtPrice)
	require.NoError(t, err)
	assert.Equal(t, []string{"0", "1"}, []string{after[0].Liquidity.String(), after[1].Liquidity.String()})
	for _, g := range before {
		assert.Zero(t, g.Tick, "poke wrote to the gauges it was asked about")
	}
	// Either gauge reverts the swap.
	before[1].Liquidity = uint256.NewInt(4)
	_, err = before.poke(&sqrtPrice)
	assert.ErrorIs(t, err, ErrGaugeLiquidity)
	_, err = before.poke(new(uint256.Int))
	assert.Error(t, err)
}
