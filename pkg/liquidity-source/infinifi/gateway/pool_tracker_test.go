package gateway

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

var caller = common.HexToAddress("0x000000000000000000000000000000000000dEaD")

// mappingSlot is the storage slot of a mapping value at baseSlot, keys from the innermost one, in
// Solidity's layout keccak256(abi.encode(key, slot)).
func mappingSlot(baseSlot uint64, keys ...[]byte) string {
	slot := common.BigToHash(new(big.Int).SetUint64(baseSlot))
	for _, key := range keys {
		slot = crypto.Keccak256Hash(common.LeftPadBytes(key, 32), slot.Bytes())
	}
	return slot.String()
}

// Runs only with INFINIFI_ETH_RPC_URL: the tracked redeem state must equal what the chain returns
// at the block the tracker reported, and the simulator must quote what InfiniFiGateway.redeem pays
// at that block.
func TestLivePoolTracker_Redeem(t *testing.T) {
	client := testutil.DialLive(t, testutil.LiveURL(t, "INFINIFI_ETH_RPC_URL"))
	var configs []Config
	require.NoError(t, json.Unmarshal(ethereumPoolData, &configs))
	cfg := configs[0]

	p := entity.Pool{
		Address:  strings.ToLower(cfg.Gateway),
		Exchange: cfg.DexID,
		Type:     DexType,
		Extra:    "{}",
		Tokens: []*entity.PoolToken{
			{Address: strings.ToLower(cfg.USDC)},
			{Address: strings.ToLower(cfg.IUSD)},
			{Address: strings.ToLower(cfg.SIUSD)},
		},
	}
	got, err := getPoolState(t.Context(), client.Ethrpc, &cfg, &p)
	require.NoError(t, err)
	require.NotZero(t, got.BlockNumber)
	blockNumber := new(big.Int).SetUint64(got.BlockNumber)
	block := hexutil.EncodeUint64(got.BlockNumber)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	require.NotNil(t, extra.Redeem)
	rs := extra.Redeem

	call := func(a abi.ABI, to common.Address, method string, out any, args ...any) {
		t.Helper()
		data, err := a.Pack(method, args...)
		require.NoError(t, err)
		res, err := client.Eth.CallContract(t.Context(), ethereum.CallMsg{To: &to, Data: data}, blockNumber)
		require.NoError(t, err)
		require.NoError(t, a.UnpackIntoInterface(out, method, res))
	}
	storage := func(contract common.Address, slot common.Hash) common.Hash {
		t.Helper()
		res, err := client.Eth.StorageAt(t.Context(), contract, slot, blockNumber)
		require.NoError(t, err)
		return common.BytesToHash(res)
	}

	var controller common.Address
	call(gatewayABI, common.HexToAddress(cfg.Gateway), gatewayGetAddressMethod, &controller, redeemControllerName)
	assert.Equal(t, controller, rs.Controller)

	var liquidity, ratio, queueLength *big.Int
	var paused bool
	call(redeemControllerABI, controller, redeemControllerLiquidityMethod, &liquidity)
	call(redeemControllerABI, controller, redeemControllerReceiptToAssetMethod, &ratio, big.NewInt(1e18))
	call(redeemControllerABI, controller, redeemControllerQueueLengthMethod, &queueLength)
	call(redeemControllerABI, controller, coreControlledPausedMethod, &paused)
	assert.Equal(t, liquidity.String(), rs.Liquidity.String())
	assert.Equal(t, ratio.String(), rs.Ratio.String())
	assert.Equal(t, queueLength.String(), rs.QueueLength.String())
	assert.Equal(t, paused, rs.Paused)

	var minAmount *big.Int
	var hook, rebalancer, registry common.Address
	call(redeemControllerABI, controller, redeemControllerMinRedemptionAmountMethod, &minAmount)
	call(redeemControllerABI, controller, redeemControllerBeforeRedeemHookMethod, &hook)
	assert.Equal(t, minAmount.String(), rs.MinAmount.String())
	require.Equal(t, hook, rs.Hook)
	call(beforeRedeemHookABI, hook, hookManualRebalancerMethod, &rebalancer)
	call(beforeRedeemHookABI, hook, hookFarmRegistryMethod, &registry)
	assert.Equal(t, rebalancer, rs.Rebalancer)
	assert.Equal(t, registry, rs.FarmRegistry)
	call(beforeRedeemHookABI, hook, coreControlledPausedMethod, &paused)
	assert.Equal(t, paused, rs.HookPaused)
	call(pausableABI, rebalancer, coreControlledPausedMethod, &paused)
	assert.Equal(t, paused, rs.RebalancerPaused)

	length := storage(rs.Hook, common.BigToHash(big.NewInt(hookFarmsSlot))).Big().Int64()
	require.Positive(t, length)
	require.Len(t, rs.Farms, int(length))
	for i := range length {
		farm := common.Address(storage(rs.Hook, hookFarmSlot(int(i))).Bytes()[12:])
		assert.Equal(t, farm, rs.Farms[i].Address)
		var farmLiquidity *big.Int
		call(farmABI, farm, farmLiquidityMethod, &farmLiquidity)
		assert.Equal(t, farmLiquidity.String(), rs.Farms[i].Liquidity.String(), farm)
		var farmPaused, isFarm bool
		call(farmABI, farm, coreControlledPausedMethod, &farmPaused)
		call(farmRegistryABI, registry, farmRegistryIsFarmMethod, &isFarm, farm)
		assert.Equal(t, farmPaused, rs.Farms[i].Paused, farm)
		assert.Equal(t, isFarm, rs.Farms[i].IsFarm, farm)
	}

	// gateway.redeem for a funded holder, at the same block
	onChain := func(amount string) *big.Int {
		t.Helper()
		data, err := gatewayABI.Pack("redeem", caller, bignumber.NewBig10(amount), big.NewInt(0))
		require.NoError(t, err)
		gateway := common.HexToAddress(cfg.Gateway)
		// caller's iUSD balance and allowance to the gateway (ERC20 slots 1 and 2)
		funded := hexutil.Encode(common.LeftPadBytes(bignumber.TenPowInt(30).Bytes(), 32))
		allowed := hexutil.Encode(common.HexToHash("0x" + strings.Repeat("f", 64)).Bytes())
		overrides := map[string]any{cfg.IUSD: map[string]any{"stateDiff": map[string]any{
			mappingSlot(1, caller[:]): funded, mappingSlot(2, caller[:], gateway[:]): allowed,
		}}}
		var out hexutil.Bytes
		require.NoError(t, client.RPC.CallContext(t.Context(), &out, "eth_call",
			map[string]any{"from": caller.Hex(), "to": gateway.Hex(), "data": hexutil.Encode(data)}, block, overrides))
		var paid *big.Int
		require.NoError(t, gatewayABI.UnpackIntoInterface(&paid, "redeem", out))
		return paid
	}

	sim, err := NewPoolSimulator(got)
	require.NoError(t, err)
	quote := func(amount *big.Int) (*testutil.CalcAmountOutResult, error) {
		return testutil.CalcAmountOutNative(testutil.LegacySim{IPoolSim: sim},
			pool.TokenAmount{Token: strings.ToLower(cfg.IUSD), Amount: amount}, strings.ToLower(cfg.USDC), nil)
	}
	// owed is what a redeem of amount is worth, paid in full or not
	owed := func(amount *big.Int) *big.Int {
		return new(big.Int).Div(new(big.Int).Mul(amount, ratio), bignumber.TenPowInt(18))
	}

	// 1B iUSD is more than the controller and the farms hold: the chain pays all it can and queues
	// the rest, which the simulator does not quote.
	huge := bignumber.NewBig10("1000000000000000000000000000")
	capacity := onChain(huge.String())
	require.Negative(t, capacity.Cmp(owed(huge)), "1B iUSD paid in full")
	_, err = quote(huge)
	require.ErrorIs(t, err, pool.ErrNotEnoughInventory)

	// the largest redeem paid in full, one asset wei more, and a small one
	atCapacity := new(big.Int).Div(new(big.Int).Mul(capacity, bignumber.TenPowInt(18)), ratio)
	for owed(atCapacity).Cmp(capacity) < 0 {
		atCapacity.Add(atCapacity, big.NewInt(1))
	}
	overCapacity := new(big.Int).Div(new(big.Int).Mul(new(big.Int).Add(capacity, big.NewInt(1)), bignumber.TenPowInt(18)), ratio)
	for owed(overCapacity).Cmp(capacity) <= 0 {
		overCapacity.Add(overCapacity, big.NewInt(1))
	}
	for _, c := range []struct {
		amount *big.Int
		inFull bool
	}{{bignumber.NewBig10(oneThousand), true}, {atCapacity, true}, {overCapacity, false}} {
		paid := onChain(c.amount.String())
		quoted, err := quote(c.amount)
		if c.inFull {
			require.Equal(t, owed(c.amount).String(), paid.String(), "%s iUSD paid in full", c.amount)
			require.NoError(t, err, "%s iUSD", c.amount)
			assert.Equal(t, paid.String(), quoted.TokenAmountOut.Amount.String(), "%s iUSD", c.amount)
		} else {
			require.Equal(t, capacity.String(), paid.String(), "%s iUSD paid in part", c.amount)
			require.ErrorIs(t, err, pool.ErrNotEnoughInventory, "%s iUSD", c.amount)
		}
	}
}

// A controller whose hook is replaced by a contract without BeforeRedeemHookPriority's getters: the
// refresh still succeeds with fresh supplies, the redeem paths stop quoting, and mint and stake keep
// quoting. The pool starts from a readable redeem state, which must not be kept.
func TestPoolTracker_UnreadableRedeemStateKeepsOtherPaths(t *testing.T) {
	t.Parallel()
	const head = 26564706
	var configs []Config
	require.NoError(t, json.Unmarshal(ethereumPoolData, &configs))
	cfg := configs[0]

	stored := loadPoolAt26564706(t)
	var storedExtra Extra
	require.NoError(t, json.Unmarshal([]byte(stored.Extra), &storedExtra))
	require.NotNil(t, storedExtra.Redeem)
	require.False(t, storedExtra.Redeem.Unreadable)
	storedExtra.LIUSDBuckets = nil
	extraBytes, err := json.Marshal(storedExtra)
	require.NoError(t, err)
	stored.Extra = string(extraBytes)
	stored.Tokens = stored.Tokens[:3]

	controller := common.HexToAddress("0xCb1747E89a43DEdcF4A2b831a0D94859EFeC7601")
	unknownHook := common.HexToAddress("0x00000000000000000000000000000000000c0de1")
	supply, _ := new(big.Int).SetString(oneMillion, 10)
	assets := new(big.Int).Mul(supply, big.NewInt(2))
	responder := testutil.NewMethodResponder(t, gatewayABI, erc20ABI, erc4626ABI, lockingControllerABI,
		redeemControllerABI, beforeRedeemHookABI, farmABI, farmRegistryABI, pausableABI).
		Set(coreControlledPausedMethod, false).
		Set(erc20TotalSupplyMethod, supply).
		Set(erc4626TotalAssetsMethod, assets).
		Set("getEnabledBuckets", []uint32{}).
		Set(gatewayGetAddressMethod, controller).
		Set(redeemControllerBeforeRedeemHookMethod, unknownHook) // the hook's getters are left unset: they revert
	node := testutil.NewNodeStub(t, 1, head, func(c testutil.NodeCall) ([]byte, error) {
		ret, _, err := testutil.Multicall(*c.To, c.Data, c.Block, 1, responder.Respond)
		return ret, err
	})

	got, err := getPoolState(t.Context(), node.Client(), &cfg, &stored)
	require.NoError(t, err)
	assert.EqualValues(t, head, got.BlockNumber)

	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(got.Extra), &extra))
	require.NotNil(t, extra.Redeem)
	assert.True(t, extra.Redeem.Unreadable)
	assert.Equal(t, controller, extra.Redeem.Controller)
	assert.Equal(t, supply, extra.IUSDSupply.ToBig())
	assert.Equal(t, assets, extra.SIUSDTotalAssets.ToBig())

	sim, err := NewPoolSimulator(got)
	require.NoError(t, err)
	testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: sim}, map[int]map[int]map[string]string{
		iusdIdx: {
			usdcIdx:  {oneThousand: ""},                      // redeem: not quoted
			siusdIdx: {oneThousand: "500000000000000000000"}, // stake at 1 siUSD per 2 iUSD
		},
		siusdIdx: {usdcIdx: {oneThousand: ""}},           // unstake then redeem: not quoted
		usdcIdx:  {iusdIdx: {oneThousand0: oneThousand}}, // mint 1:1
	})
	_, err = testutil.LegacySim{IPoolSim: sim}.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: got.Tokens[iusdIdx].Address, Amount: bignumber.NewBig(oneThousand)},
		TokenOut:      got.Tokens[usdcIdx].Address,
	})
	assert.ErrorIs(t, err, ErrRedeemStateUnreadable)
}
