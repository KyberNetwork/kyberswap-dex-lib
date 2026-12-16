package lotflow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

func TestExpiresAt(t *testing.T) {
	const trackedAt = int64(1_700_000_000)
	newHook := func(staleCheck bool) uniswapv4.Hook {
		return uniswapv4.HookFactories[HookAddresses[0]](&uniswapv4.HookParam{
			HookExtra: uniswapv4.HookExtra(`{}`), TrackedAt: trackedAt, StaleCheck: staleCheck})
	}
	h, ok := newHook(true).(uniswapv4.HookWithExpiry)
	require.True(t, ok)
	require.Equal(t, time.Unix(trackedAt+MaxAgeSec, 0), h.ExpiresAt())
	require.Equal(t, h.ExpiresAt(), newHook(true).CloneState().(uniswapv4.HookWithExpiry).ExpiresAt())
	require.True(t, newHook(false).(uniswapv4.HookWithExpiry).ExpiresAt().IsZero())
}
