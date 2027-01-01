package deli

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

const brokenPool = "0x45e67b57"

func decodeGauges(t *testing.T, raw string) gauges {
	t.Helper()
	var extra hookExtra
	require.NoError(t, json.Unmarshal([]byte(raw), &extra))
	return extra.Gauges
}

func gaugeKey(address string) common.Hash { return common.HexToHash(address) }

func TestTrack_ReadsBothGauges(t *testing.T) {
	t.Parallel()
	f := loadChainFixture(t)
	p := f.pool(t, brokenPool)
	n := newFakeNode(f)
	got := decodeGauges(t, track(t, n, f, p, "", nil))
	require.Len(t, got, 2)
	for _, g := range got {
		assert.NotEmpty(t, g.Ticks)
		assert.Nil(t, g.Lo)
		assert.Nil(t, g.Hi)
		assert.False(t, g.Fresh)
		for i := 1; i < len(g.Ticks); i++ {
			assert.Less(t, g.Ticks[i-1].Index, g.Ticks[i].Index)
		}
	}
	assert.LessOrEqual(t, n.http.Load(), int32(8))
}

// IncentiveGauge.pokePool returns early for a pool that never had a reward token.
func TestTrack_SkipsIncentiveGaugeWithoutRewards(t *testing.T) {
	t.Parallel()
	f := loadChainFixture(t)
	p := f.pool(t, brokenPool)
	n := newFakeNode(f)
	n.set(gaugeKey(f.Gauges[p.Hook][1]), mappingSlot(common.HexToHash(p.Address), uintKey(13)), common.Hash{})
	assert.Len(t, decodeGauges(t, track(t, n, f, p, "", nil)), 1)
}

func TestTrack_FreshGauge(t *testing.T) {
	t.Parallel()
	f := loadChainFixture(t)
	p := f.pool(t, brokenPool)
	n := newFakeNode(f)
	head := addSlot(mappingSlot(common.HexToHash(p.Address), uintKey(8)), stateHeadOffset)
	n.set(gaugeKey(f.Gauges[p.Hook][0]), head, common.Hash{})
	got := decodeGauges(t, track(t, n, f, p, "", nil))
	require.Len(t, got, 2)
	assert.True(t, got[0].Fresh)
	assert.Zero(t, got[0].Liquidity.Sign())
	assert.False(t, got[1].Fresh)
}

// At tick spacing 1 only the words around the pool's tick are read, and the state says which.
func TestTrack_BoundsSmallTickSpacing(t *testing.T) {
	t.Parallel()
	f := loadChainFixture(t)
	p := f.pool(t, brokenPool)
	p.TickSpacing = 1
	for tick, bounded := range map[int][2]bool{0: {true, true}, -887272: {false, true}, 887271: {true, false}} {
		p.Tick = tick
		n := newFakeNode(f)
		got := decodeGauges(t, track(t, n, f, p, "", nil))
		require.Len(t, got, 2)
		assert.Equal(t, bounded, [2]bool{got[0].Lo != nil, got[0].Hi != nil}, tick)
		if got[0].Lo != nil && got[0].Hi != nil {
			assert.Equal(t, maxWords<<8, *got[0].Hi-*got[0].Lo)
		}
		if got[0].Lo != nil {
			assert.LessOrEqual(t, *got[0].Lo, tick)
		}
		if got[0].Hi != nil {
			assert.Greater(t, *got[0].Hi, tick)
		}
		assert.LessOrEqual(t, n.http.Load(), int32(16))
	}
}

// Failed reads, state overrides and a missing block keep the stored states.
func TestTrack_KeepsStoredState(t *testing.T) {
	t.Parallel()
	f := loadChainFixture(t)
	p := f.pool(t, brokenPool)
	const stored = `{"g":[{"l":1,"t":2}]}`

	n := newFakeNode(f)
	n.failRead = true
	assert.Equal(t, stored, track(t, n, f, p, stored, nil))
	assert.Empty(t, track(t, n, f, p, "", nil))

	n = newFakeNode(f)
	assert.Equal(t, stored, track(t, n, f, p, stored, map[common.Address]gethclient.OverrideAccount{{1}: {}}))
	assert.Zero(t, n.http.Load())

	ent := p.entity(t, stored)
	param := &uniswapv4.HookParam{RpcClient: n.client(t), Pool: &ent, HookExtra: uniswapv4.HookExtra(stored)}
	hook, ok := uniswapv4.GetHook(common.HexToAddress(p.Hook), param)
	require.True(t, ok)
	got, err := hook.Track(ctx, param)
	require.NoError(t, err)
	assert.Equal(t, stored, string(got))
	assert.Zero(t, n.http.Load())
}

func TestTrack_UnknownGaugeIsNotRead(t *testing.T) {
	t.Parallel()
	f := loadChainFixture(t)
	p := f.pool(t, brokenPool)
	f.Gauges = map[string][2]string{p.Hook: {"0x0000000000000000000000000000000000000001",
		"0x0000000000000000000000000000000000000002"}}
	assert.Empty(t, track(t, newFakeNode(f), f, p, `{"g":[]}`, nil))
}

// State stored before hX existed, or of another shape, quotes without gauges.
func TestHook_StateWithoutGauges(t *testing.T) {
	t.Parallel()
	p := loadChainFixture(t).pool(t, brokenPool)
	for _, extra := range []string{"", "null", "{}", `{"g":null}`} {
		_, err := p.swap(p.sim(t, extra), true, uint256.NewInt(1e15))
		assert.NoError(t, err, extra)
	}
}

// A clone's swaps move its own gauges only, and a quote alone moves none.
func TestHook_CloneOwnsItsGauges(t *testing.T) {
	t.Parallel()
	hook := &Hook{gauges: gauges{{Liquidity: big.NewInt(5), Tick: 1}}}
	cloned := hook.CloneState().(*Hook)
	cloned.UpdateBalance(&swapInfo{gauges: gauges{{Liquidity: big.NewInt(7), Tick: 2}}})
	assert.Equal(t, 2, cloned.gauges[0].Tick)
	assert.Equal(t, 1, hook.gauges[0].Tick)
	for _, info := range []any{nil, &swapInfo{}, 1} {
		cloned.UpdateBalance(info)
		assert.Equal(t, 2, cloned.gauges[0].Tick)
	}
}

// DeliHook reverts with Slippage() unless the pool consumes the whole input.
func TestHook_RefusesPartialFill(t *testing.T) {
	t.Parallel()
	hook := &Hook{FeeTier: uint256.NewInt(3000), isWBTLToken0: true}
	for remaining, want := range map[*uint256.Int]error{nil: nil, uint256.NewInt(0): nil, uint256.NewInt(1): ErrPartialFill} {
		_, err := hook.AfterSwap(&uniswapv4.AfterSwapParams{
			BeforeSwapParams: &uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: uint256.NewInt(9)},
			AmountIn:         uint256.NewInt(9), AmountOut: uint256.NewInt(9), RemainingAmountIn: remaining})
		assert.ErrorIs(t, err, want)
	}
}
