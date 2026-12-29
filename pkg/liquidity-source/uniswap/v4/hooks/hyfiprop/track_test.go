package hyfiprop

import (
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Views recorded from the Base contract's ETH/USDC pair; the balances are made up. A native currency
// is paid from the contract's ETH balance, so a read of the wrapped native's balance is unrecorded.
func TestTrack_NativeCurrencyPaysFromEthBalance(t *testing.T) {
	t.Parallel()
	const (
		poolId     = "b4e618ed434708f44eee83dbfa5736319d8ec15f886d9319afb3963d38119614"
		weth       = "0x4200000000000000000000000000000000000006"
		usdc       = "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913"
		multicall3 = "0xca11bde05977b3631167028862be2a173976ca11"
	)
	hook := HookAddresses[1]
	hookHex := strings.ToLower(hook.Hex())
	arg := strings.Repeat("0", 24) + hookHex[2:]
	word := func(hex string) string { return strings.Repeat("0", 64-len(hex)) + hex }
	calls := map[string]string{
		hookHex + " 0xf1a8151c" + poolId: "0x" + word("2540be400") + word("31bced02db0000") + word("0") +
			word("1") + word("fa"),
		hookHex + " 0xf9ae4714" + poolId: "0x" +
			"00000000000000000273400000000100000002680d6b30c9ae00000274360001" +
			word("8fad54e33ef700000000003cec") + strings.Repeat(word("0"), 4),
		hookHex + " 0x4b1317ae" + poolId: "0x" + word("27436"),
		multicall3 + " 0x4d2301cc" + arg: "0x" + word("de0b6b3a7640000"), // 1e18 ETH
		usdc + " 0x70a08231" + arg:       "0x" + word("1ef4a20"),         // 32.46 USDC
	}
	staticExtra, err := json.Marshal(uniswapv4.StaticExtra{IsNative: [2]bool{true, false}, HooksAddress: hook})
	require.NoError(t, err)
	h, ok := uniswapv4.GetHook(hook, &uniswapv4.HookParam{})
	require.True(t, ok)

	raw, err := h.Track(t.Context(), &uniswapv4.HookParam{
		Cfg:       &uniswapv4.Config{Multicall3Address: multicall3},
		RpcClient: testutil.NewMulticallStub(t, testutil.RecordedCalls(t, calls)).Client(),
		Pool: &entity.Pool{Address: "0x" + poolId, StaticExtra: string(staticExtra),
			Tokens: []*entity.PoolToken{{Address: weth}, {Address: usdc}}},
		HookAddress: common.Address(hook),
	})
	require.NoError(t, err)

	var got Hook
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, "1000000000000000000", got.Inventory[0].Dec())
	assert.Equal(t, "32459296", got.Inventory[1].Dec())
	assert.Equal(t, "10000000000", got.Cfg.TickWidth.Dec())
	assert.Equal(t, "14000000000000000", got.Cfg.BaseLiqUnit.Dec())
	assert.Equal(t, uint64(250), got.Cfg.ExpireAfter)
	assert.True(t, got.Cfg.BaseIsC0)
	assert.Equal(t, "160822", got.Progress.Dec())
}
