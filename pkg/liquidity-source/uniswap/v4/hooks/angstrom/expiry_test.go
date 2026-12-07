package angstrom

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

func TestExpiresAt(t *testing.T) {
	const attestedAt = int64(1_700_000_000)
	newHook := func(staleCheck bool) uniswapv4.Hook {
		return NewHook(&uniswapv4.HookParam{Cfg: &uniswapv4.Config{}, HookAddress: HookAddresses[0],
			HookExtra: uniswapv4.HookExtra(`{"latestAttestationsTime":1700000000}`), StaleCheck: staleCheck})
	}
	h, ok := newHook(true).(uniswapv4.HookWithExpiry)
	require.True(t, ok)
	require.Equal(t, time.Unix(attestedAt, 0).Add(time.Minute), h.ExpiresAt())
	require.True(t, newHook(false).(uniswapv4.HookWithExpiry).ExpiresAt().IsZero())
}
