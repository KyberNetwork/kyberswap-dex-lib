package cl

import (
	"context"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// A registered hook must never be auto-calibrated; an unregistered one goes to the fallback.
func TestGetHook_Fallback(t *testing.T) {
	registered, unknown := common.HexToAddress("0xfa11"), common.HexToAddress("0xfa12")
	RegisterHooksFactory(BaseFactory(valueobject.ExchangePancakeInfinityCLAlpha), registered)
	prev := fallbackHookFactory
	t.Cleanup(func() { fallbackHookFactory = prev; delete(HookFactories, registered) })
	SetFallbackHookFactory(func(*HookParam) Hook { return &BaseHook{Exchange: "pancake-infinity-cl-fee"} })

	hook, ok := GetHook(registered, &HookParam{})
	assert.True(t, ok)
	assert.Equal(t, valueobject.ExchangePancakeInfinityCLAlpha, hook.GetExchange())

	hook, ok = GetHook(unknown, &HookParam{})
	assert.True(t, ok)
	assert.Equal(t, "pancake-infinity-cl-fee", hook.GetExchange())
}

type recordingHook struct {
	*BaseHook
	swapFee float64
	extra   string
}

func (h *recordingHook) Track(_ context.Context, p *HookParam) ([]byte, error) {
	h.swapFee, h.extra = p.Pool.SwapFee, p.Pool.Extra
	return nil, nil
}

// Track must see the fee, price and ticks of this update, not the stored pool's: auto-calibration
// compares on-chain quotes with a simulator built from them.
func TestResolveHookState_TrackSeesFreshState(t *testing.T) {
	hook := &recordingHook{BaseHook: &BaseHook{}}
	p := &entity.Pool{SwapFee: 9999, Extra: `{"sqrtPriceX96":1,"hX":{"a":1}}`, StaticExtra: `{}`}
	result := &FetchRPCResult{Liquidity: uint256.NewInt(1), TickSpacing: 1, SwapFee: 300,
		Slot0: Slot0Data{SqrtPriceX96: uint256.NewInt(12345)}}

	_, err := (&PoolTracker{}).resolveHookState(t.Context(), hook,
		&HookParam{Cfg: &Config{}, Pool: p}, result, nil)
	require.NoError(t, err)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(hook.extra), &extra))
	assert.Equal(t, float64(300), hook.swapFee)
	assert.Equal(t, uint256.NewInt(12345), extra.SqrtPriceX96)
	assert.JSONEq(t, `{"a":1}`, string(extra.HookExtra), "last update's hook state")
}
