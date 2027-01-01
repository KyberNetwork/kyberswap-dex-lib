package integral

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/int256"
	v3Entities "github.com/KyberNetwork/uniswapv3-sdk-uint256/entities"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/algebra/integral/nami"
	sourcePool "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	abipkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	pluginFeeToken0 = "0x2222222222222222222222222222222222222222"
	pluginFeeToken1 = "0x3333333333333333333333333333333333333333"
)

func pluginFeePool(t *testing.T, mutate func(*Extra)) *PoolSimulator {
	t.Helper()
	extra := Extra{
		Liquidity: uint256.NewInt(1e18),
		GlobalState: GlobalState{Price: uint256.MustFromBig(new(big.Int).Lsh(big.NewInt(1), 96)), Tick: 0,
			LastFee: 500, Unlocked: true},
		Ticks: []v3Entities.Tick{
			{Index: -6000, LiquidityGross: uint256.NewInt(1e18), LiquidityNet: int256.NewInt(1e18)},
			{Index: 6000, LiquidityGross: uint256.NewInt(1e18), LiquidityNet: int256.NewInt(-1e18)},
		},
		TickSpacing: 60,
	}
	mutate(&extra)
	b, err := json.Marshal(extra)
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address: "0x1111111111111111111111111111111111111111", Exchange: DexType, Type: DexType,
		Reserves: entity.PoolReserves{"1000000000000000000", "1000000000000000000"},
		Tokens: []*entity.PoolToken{
			{Address: pluginFeeToken0, Decimals: 18, Swappable: true},
			{Address: pluginFeeToken1, Decimals: 18, Swappable: true},
		},
		Extra: string(b), StaticExtra: `{}`,
	})
	require.NoError(t, err)
	return sim
}

func quoteOut(sim *PoolSimulator, zeroToOne bool, amount int64) (*sourcePool.CalcAmountOutResult, error) {
	in, out := pluginFeeToken0, pluginFeeToken1
	if !zeroToOne {
		in, out = out, in
	}
	return sim.CalcAmountOut(sourcePool.CalcAmountOutParams{
		TokenAmountIn: sourcePool.TokenAmount{Token: in, Amount: big.NewInt(amount)}, TokenOut: out})
}

func quoteIn(sim *PoolSimulator, zeroToOne bool, amount int64) (*sourcePool.CalcAmountInResult, error) {
	in, out := pluginFeeToken0, pluginFeeToken1
	if !zeroToOne {
		in, out = out, in
	}
	return sim.CalcAmountIn(sourcePool.CalcAmountInParams{
		TokenAmountOut: sourcePool.TokenAmount{Token: out, Amount: big.NewInt(amount)}, TokenIn: in})
}

const unknownPlugin = DYNAMIC_FEE_FLAG | BEFORE_SWAP_FLAG

// A DYNAMIC_FEE pool of no known plugin quotes with the fee() the tracker stored as a fixed dynamic fee,
// as a pool whose lastFee is that fee does, and keeps doing so after a swap.
func TestUnknownPluginFeePricesWithFee(t *testing.T) {
	const amount = 1e15
	unknown := pluginFeePool(t, func(e *Extra) {
		e.GlobalState.PluginConfig = unknownPlugin
		e.DynamicFee = &DynamicFeeConfig{BaseFee: 10000}
	})
	want := pluginFeePool(t, func(e *Extra) { e.GlobalState.LastFee = 10000 })
	stale := pluginFeePool(t, func(e *Extra) {})

	for _, zeroToOne := range []bool{true, false} {
		got, err := quoteOut(unknown, zeroToOne, amount)
		require.NoError(t, err)
		ref, err := quoteOut(want, zeroToOne, amount)
		require.NoError(t, err)
		old, err := quoteOut(stale, zeroToOne, amount)
		require.NoError(t, err)
		assert.Equal(t, ref.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
		assert.Equal(t, ref.Fee.Amount, got.Fee.Amount)
		assert.NotEqual(t, old.TokenAmountOut.Amount, got.TokenAmountOut.Amount)

		gotIn, err := quoteIn(unknown, zeroToOne, amount)
		require.NoError(t, err)
		refIn, err := quoteIn(want, zeroToOne, amount)
		require.NoError(t, err)
		assert.Equal(t, refIn.TokenAmountIn.Amount, gotIn.TokenAmountIn.Amount)
	}

	got, err := quoteOut(unknown, true, amount)
	require.NoError(t, err)
	ref, err := quoteOut(want, true, amount)
	require.NoError(t, err)
	unknown.UpdateBalance(sourcePool.UpdateBalanceParams{SwapInfo: got.SwapInfo})
	want.UpdateBalance(sourcePool.UpdateBalanceParams{SwapInfo: ref.SwapInfo})
	assert.Equal(t, uint16(10000), unknown.globalState.LastFee)
	got, err = quoteOut(unknown, true, amount)
	require.NoError(t, err)
	ref, err = quoteOut(want, true, amount)
	require.NoError(t, err)
	assert.Equal(t, ref.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
}

// A fee() of zero keeps lastFee, which quotes less than the pool gives.
func TestUnknownPluginFeeOfZeroKeepsLastFee(t *testing.T) {
	zero := pluginFeePool(t, func(e *Extra) {
		e.GlobalState.PluginConfig = unknownPlugin
		e.DynamicFee = &DynamicFeeConfig{}
	})
	want := pluginFeePool(t, func(e *Extra) {})
	got, err := quoteOut(zero, true, 1e15)
	require.NoError(t, err)
	ref, err := quoteOut(want, true, 1e15)
	require.NoError(t, err)
	assert.Equal(t, ref.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
}

// A fee() that reverted left no dynamic fee, and so did the tracker that did not know to read it.
func TestUnknownPluginFeeUnreadableErrors(t *testing.T) {
	sim := pluginFeePool(t, func(e *Extra) { e.GlobalState.PluginConfig = unknownPlugin })
	for _, zeroToOne := range []bool{true, false} {
		_, err := quoteOut(sim, zeroToOne, 1e15)
		assert.ErrorIs(t, err, ErrUnknownPluginFee)
		_, err = quoteIn(sim, zeroToOne, 1e15)
		assert.ErrorIs(t, err, ErrUnknownPluginFee)
	}
}

func TestHasUnknownFeeModel(t *testing.T) {
	factors := &SlidingFeeConfig{ZeroToOneFeeFactor: uint256.NewInt(1), OneToZeroFeeFactor: uint256.NewInt(1)}
	for name, tc := range map[string]struct {
		config  uint8
		dynamic *DynamicFeeConfig
		sliding *SlidingFeeConfig
		nami    *nami.Config
		want    bool
	}{
		"no dynamic fee":                 {0, nil, nil, nil, false},
		"before swap only":               {BEFORE_SWAP_FLAG, nil, nil, nil, false},
		"dynamic fee without beforeSwap": {DYNAMIC_FEE_FLAG, nil, nil, nil, false},
		"dynamic fee, no model":          {unknownPlugin, nil, nil, nil, true},
		"dynamic fee, failed sliding":    {unknownPlugin, nil, &SlidingFeeConfig{}, nil, true},
		"dynamic fee config":             {unknownPlugin, &DynamicFeeConfig{}, nil, nil, false},
		"sliding fee":                    {unknownPlugin, nil, factors, nil, false},
		"nami":                           {unknownPlugin, nil, nil, &nami.Config{}, false},
		"unknown but no dynamic flag":    {AFTER_SWAP_FLAG | BEFORE_SWAP_FLAG, nil, nil, nil, false},
	} {
		assert.Equal(t, tc.want, hasUnknownFeeModel(tc.config, tc.dynamic, tc.sliding, tc.nami), name)
	}
}

// Without beforeSwap, or without DYNAMIC_FEE, lastFee is the fee.
func TestNoBeforeSwapDynamicFeeUsesLastFee(t *testing.T) {
	want := pluginFeePool(t, func(e *Extra) {})
	ref, err := quoteOut(want, true, 1e15)
	require.NoError(t, err)
	for _, config := range []uint8{BEFORE_SWAP_FLAG, DYNAMIC_FEE_FLAG} {
		sim := pluginFeePool(t, func(e *Extra) { e.GlobalState.PluginConfig = config })
		got, err := quoteOut(sim, true, 1e15)
		require.NoError(t, err)
		assert.Equal(t, ref.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
	}
}

var pluginFeeAddr = common.HexToAddress("0x4444444444444444444444444444444444444444")

// pluginFeeTracker is a tracker of a chain whose pool has pluginConfig and a plugin answering what setup
// sets, fee() of the pool among it when it does not revert.
func pluginFeeTracker(t *testing.T, pluginConfig uint8, setup func(*testutil.MethodResponder)) (*PoolTracker,
	*testutil.MulticallStub, *testutil.MethodResponder) {
	state := testutil.NewMethodResponder(t, poolV12ABI, basePluginV2ABI, abipkg.Erc20ABI)
	stub := testutil.NewMulticallStub(t, state.Respond).At(500, 1)
	state.Set("liquidity", big.NewInt(1000)).
		Set("globalState", new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(0), uint16(500), pluginConfig, uint16(0), true).
		Set("tickSpacing", big.NewInt(60)).
		Set("plugin", pluginFeeAddr).
		Set("balanceOf", big.NewInt(1e18))
	if setup != nil {
		setup(state)
	}
	return NewPoolTracker(&Config{DexID: DexType}, stub.Client(), nil), stub, state
}

func fetchPluginFee(t *testing.T, tracker *PoolTracker) *FetchRPCResult {
	p := stateBlockPool(100, "")
	res, err := tracker.FetchRPCData(t.Context(), &p, 0, nil)
	require.NoError(t, err)
	return res
}

// A pool whose beforeSwap asks a DYNAMIC_FEE plugin of no known model costs one more call, to the pool, at
// the block of its state; a plugin whose fee the tracker reads, or a pool without both flags, none.
func TestTrackerReadsFeeOfUnknownPluginOnly(t *testing.T) {
	pool := common.HexToAddress(stateBlockPool(0, "").Address)

	withFee := func(state *testutil.MethodResponder) { state.Set("fee", uint16(10000)) }
	known := func(state *testutil.MethodResponder) {
		withFee(state)
		state.Set("feeZeroToOne", uint16(700)).Set("feeOneToZero", uint16(300))
	}
	tracker, stub, _ := pluginFeeTracker(t, unknownPlugin, known)
	res := fetchPluginFee(t, tracker)
	require.NotNil(t, res.DynamicFee)
	assert.Equal(t, DynamicFeeConfig{ZeroToOne: 700, OneToZero: 300}, *res.DynamicFee)
	knownCalls := len(stub.Targets())

	for _, config := range []uint8{0, DYNAMIC_FEE_FLAG, BEFORE_SWAP_FLAG} {
		tracker, stub, _ = pluginFeeTracker(t, config, withFee)
		assert.Nil(t, fetchPluginFee(t, tracker).DynamicFee)
		assert.Equal(t, knownCalls, len(stub.Targets()))
	}

	tracker, stub, _ = pluginFeeTracker(t, unknownPlugin, withFee)
	res = fetchPluginFee(t, tracker)
	require.NotNil(t, res.DynamicFee)
	assert.Equal(t, DynamicFeeConfig{BaseFee: 10000}, *res.DynamicFee)
	require.Equal(t, knownCalls+1, len(stub.Targets()))
	assert.Equal(t, []common.Address{pool}, stub.Targets()[knownCalls])
}

func TestTrackerFeeRevertedStoresNone(t *testing.T) {
	tracker, _, _ := pluginFeeTracker(t, unknownPlugin, nil)
	assert.Nil(t, fetchPluginFee(t, tracker).DynamicFee)
}
