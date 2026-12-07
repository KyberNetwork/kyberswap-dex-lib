package kalos

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// The hook's owner events that change a pool's tracked state decode to that pool's id; the rest decode to nothing.
func TestPoolFactory(t *testing.T) {
	t.Parallel()
	id := common.HexToHash("0xabcdef")
	f := &PoolFactory{}
	require.IsType(t, f, poolfactory.StaticFactoryMap()[HookAddresses[0]])

	for _, name := range []string{"PoolFeeParamsSet", "PoolConfigSet", "BookFrozen", "BookUnfrozen"} {
		got, err := f.DecodePoolAddressesFromFactoryLog(context.Background(), ethtypes.Log{
			Address: HookAddresses[0], Topics: []common.Hash{kalosDynamicABI.Events[name].ID, id}})
		require.NoError(t, err)
		require.Equal(t, []string{hexutil.Encode(id[:])}, got, name)
	}

	for name, log := range map[string]ethtypes.Log{
		"no topics":    {Address: HookAddresses[0]},
		"no pool id":   {Address: HookAddresses[0], Topics: []common.Hash{common.HexToHash("0x1234")}},
		"other event":  {Address: HookAddresses[0], Topics: []common.Hash{common.HexToHash("0xdead"), id}},
		"zero address": {Topics: []common.Hash{kalosDynamicABI.Events["PoolConfigSet"].ID, id}},
	} {
		got, err := f.DecodePoolAddressesFromFactoryLog(context.Background(), log)
		require.NoError(t, err)
		require.Empty(t, got, name)
	}

}

// FeaturesSet carries no pool id, so the hook schedules a re-track after the last one.
func TestNextTrackAt(t *testing.T) {
	t.Parallel()
	h := &Hook{}
	require.Zero(t, h.NextTrackAt(&uniswapv4.HookParam{}))
	require.Equal(t, int64(1_000+retrackSeconds), h.NextTrackAt(&uniswapv4.HookParam{TrackedAt: 1_000}))
	_, ok := uniswapv4.Hook(h).(uniswapv4.HookWithSchedule)
	require.True(t, ok)
}

// beforeSwap charged the hook's part on the full input, so a pool that leaves input unspent reverts PartialFill.
func TestAfterSwap_PartialFill(t *testing.T) {
	t.Parallel()
	h := &Hook{}
	params := func(feeIn bool, remaining *big.Int) *uniswapv4.AfterSwapParams {
		return &uniswapv4.AfterSwapParams{
			BeforeSwapParams:  &uniswapv4.BeforeSwapParams{CalcOut: true},
			AmountIn:          big.NewInt(1e18),
			AmountOut:         big.NewInt(1e18),
			RemainingAmountIn: remaining,
			BeforeSwapResult: &uniswapv4.BeforeSwapResult{
				SwapInfo: &SwapInfo{HookFee: 3_000, FeeIn: feeIn}},
		}
	}

	_, err := h.AfterSwap(params(true, big.NewInt(1)))
	require.ErrorIs(t, err, ErrPartialFill)

	for name, p := range map[string]*uniswapv4.AfterSwapParams{
		"fee in, filled":   params(true, new(big.Int)),
		"fee in, unknown":  params(true, nil),
		"fee out, partial": params(false, big.NewInt(1)),
	} {
		_, err := h.AfterSwap(p)
		require.NoError(t, err, name)
	}
}

type remainingHook struct {
	uniswapv4.BaseHook
	remaining *big.Int
}

func (h *remainingHook) CanAfterSwap(common.Address) bool { return true }

func (h *remainingHook) AfterSwap(p *uniswapv4.AfterSwapParams) (*uniswapv4.AfterSwapResult, error) {
	h.remaining = p.RemainingAmountIn
	return &uniswapv4.AfterSwapResult{HookFee: new(big.Int)}, nil
}

// The v4 simulator hands the pool's unspent input to AfterSwap.
func TestRemainingAmountIn_Simulator(t *testing.T) {
	hookAddr := common.HexToAddress("0x00000000000000000000000000000000000d0c01")
	hook := &remainingHook{}
	_ = uniswapv4.RegisterHooks(hook, hookAddr)

	fp := fixturePools(t)[0]
	p := fp.Pool
	var se map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(p.StaticExtra), &se))
	se["hooks"], _ = json.Marshal(hookAddr)
	b, err := json.Marshal(se)
	require.NoError(t, err)
	p.StaticExtra = string(b)

	sim, err := uniswapv4.NewPoolSimulator(p, valueobject.ChainIDElysium)
	require.NoError(t, err)
	_, err = outErr(sim, p, true, big.NewInt(1e15))
	require.NoError(t, err)
	require.NotNil(t, hook.remaining)
	require.Zero(t, hook.remaining.Sign())
}
