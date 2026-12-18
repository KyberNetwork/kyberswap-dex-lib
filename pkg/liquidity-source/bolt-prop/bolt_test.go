package boltprop

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	testWETH = "0x4200000000000000000000000000000000000006"
	testBUSD = "0xbd18c8f2388ac4a007e39efdc56a68b97b92a4b1"
	testPool = "0x804d41f21bd779ce923a6e6964c3d5f9e77a465a"
)

// Real Base Sepolia simulateSwap(WETH, x) outputs of the bUSD pool (block 58131231).
// WETH 18 decimals in, bUSD 6 decimals out; the pool's bUSD reserve was 24999999972.
func testEntity(t *testing.T, ts int64) entity.Pool {
	t.Helper()
	extra, err := json.Marshal(ladder.Extra{Ladders: [2][]ladder.Point{{
		{12399140836351556, 25000000},
		{49596563345406220, 99999999},
		{123991408363515550, 250000000},
		{491005977119521600, 990000000},
	}, nil}})
	require.NoError(t, err)
	static, err := json.Marshal(StaticExtra{Pool: testPool})
	require.NoError(t, err)
	return entity.Pool{
		Address:  "bolt-prop_" + testPool + "_" + testWETH,
		Exchange: DexType, Type: DexType,
		Tokens: []*entity.PoolToken{
			{Address: testWETH, Decimals: 18, Swappable: true},
			{Address: testBUSD, Decimals: 6, Swappable: true},
		},
		Reserves: entity.PoolReserves{"0", "24999999972"},
		Extra:    string(extra), StaticExtra: string(static),
		Timestamp: ts, BlockNumber: 58131231,
	}
}

func newSim(t *testing.T, ep entity.Pool, staleCheck bool) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: ep, Opts: pool.FactoryOpts{StaleCheck: staleCheck}})
	require.NoError(t, err)
	return sim
}

func calc(sim pool.IPoolSimulator, in, out string, amt *big.Int) (*pool.CalcAmountOutResult, error) {
	return testutil.QuoteOut(sim, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: in, Amount: amt}, TokenOut: out})
}

func TestABISelectors(t *testing.T) {
	for sig, name := range map[string]string{
		"simulateSwap(address,uint256,address)": "simulateSwap", "getAllPoolFeeConfigs()": "getAllPoolFeeConfigs",
		"getConfig()": "getConfig", "getQuoteTokens()": "getQuoteTokens", "getBaseReserve()": "getBaseReserve",
	} {
		assert.Equal(t, crypto.Keccak256([]byte(sig))[:4], boltABI.Methods[name].ID, sig)
	}
	assert.Len(t, boltABI.Methods["simulateSwap"].Outputs, 4)
}

// A pool with two quote tokens gives two routes sharing one pool address, so the id must carry
// the quote token; a quote equal to the base is not a route.
func TestBuildPools(t *testing.T) {
	pools := []common.Address{common.HexToAddress(testPool)}
	cfgs := []poolConfig{{BaseToken: common.HexToAddress(testBUSD)}}
	quotes := [][]common.Address{{common.HexToAddress(testWETH), common.HexToAddress(testBUSD),
		common.HexToAddress("0x036CbD53842c5426634e7929541eC2318f3dCF7e")}}

	got, err := buildPools(DexType, pools, cfgs, quotes, 1)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.NotEqual(t, got[0].Address, got[1].Address)
	assert.Equal(t, "bolt-prop_"+testPool+"_"+testWETH, got[0].Address)
	assert.Equal(t, testWETH, got[0].Tokens[0].Address, "quote token first, base second")
	assert.Equal(t, testBUSD, got[0].Tokens[1].Address)
	assert.JSONEq(t, `{"pool":"`+testPool+`"}`, got[0].StaticExtra)
}

func TestEmptySwapFeesListsNothing(t *testing.T) {
	pools, _, err := NewPoolsListUpdater(&Config{DexID: DexType}, nil).GetNewPools(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, pools)
}

func TestQuoteMatchesChain(t *testing.T) {
	sim := newSim(t, testEntity(t, time.Now().Unix()), true)
	// Ladder nodes are chain outputs; 1 wei of float64 rounding is allowed.
	for _, c := range []struct{ in, want int64 }{
		{12399140836351556, 25000000}, {123991408363515550, 250000000}, {491005977119521600, 990000000}} {
		res, err := calc(sim, testWETH, testBUSD, big.NewInt(c.in))
		require.NoError(t, err)
		assert.InDelta(t, c.want, res.TokenAmountOut.Amount.Int64(), 1)
	}
	// Half of the 1.24e17 node, between nodes: chain returned 125000000 at this block.
	res, err := calc(sim, testWETH, testBUSD, big.NewInt(61995704181757776))
	require.NoError(t, err)
	assert.InDelta(t, 125000000, res.TokenAmountOut.Amount.Int64(), 1)
	assert.Equal(t, int64(defaultGas), res.Gas)
}

func TestOnlyQuoteToBase(t *testing.T) {
	sim := newSim(t, testEntity(t, time.Now().Unix()), true)
	_, err := calc(sim, testBUSD, testWETH, big.NewInt(1_000_000))
	assert.ErrorIs(t, err, ladder.ErrNoQuote, "Bolt pools only sell their base token")
}

// The oracle price expires within seconds, so a ladder older than maxAge must not quote when
// the stale check is on, and must quote when it is off (liquidity indexer).
func TestStaleGate(t *testing.T) {
	old := testEntity(t, time.Now().Add(-2*maxAge).Unix())
	_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: old, Opts: pool.FactoryOpts{StaleCheck: true}})
	assert.ErrorIs(t, err, ladder.ErrStale)
	_ = newSim(t, old, false)
}

// No partial fills: an output above the base reserve reverts on chain (InsufficientBase).
func TestReserveCap(t *testing.T) {
	ep := testEntity(t, time.Now().Unix())
	ep.Reserves = entity.PoolReserves{"0", "100000000"}
	sim := newSim(t, ep, true)
	_, err := calc(sim, testWETH, testBUSD, big.NewInt(491005977119521600))
	assert.ErrorIs(t, err, ladder.ErrInsufficientLiquidity)
	_, err = calc(sim, testWETH, testBUSD, big.NewInt(49596563345406220))
	assert.NoError(t, err)
}

func TestUpdateBalanceAndClone(t *testing.T) {
	sim := newSim(t, testEntity(t, time.Now().Unix()), true)
	clone := sim.CloneState()
	in := big.NewInt(123991408363515550)
	res, err := calc(sim, testWETH, testBUSD, in)
	require.NoError(t, err)
	sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: testWETH, Amount: in},
		TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})

	assert.Equal(t, "24749999972", sim.GetReserves()[1].String())
	assert.Equal(t, "24999999972", clone.GetReserves()[1].String(), "clone must not see the swap")
	assert.Equal(t, PoolMeta{BlockNumber: 58131231, Pool: testPool}, sim.GetMetaInfo(testWETH, testBUSD))
}

// The reserve is in output units, so the largest quote input is reserve * in / out of the largest
// quoted anchor; anchors that reverted (nil or zero out) are skipped.
func TestMaxQuoteIn(t *testing.T) {
	anchors := []*big.Int{big.NewInt(10), big.NewInt(100), big.NewInt(1000)}
	outs := []swapResult{{BaseOut: big.NewInt(5)}, {BaseOut: big.NewInt(50)}, {}}
	assert.Equal(t, "2000", maxQuoteIn(big.NewInt(1000), anchors, outs).String()) // 1000*100/50
	assert.Nil(t, maxQuoteIn(big.NewInt(1000), anchors, []swapResult{{}, {}, {}}))
	assert.Nil(t, maxQuoteIn(big.NewInt(0), anchors, outs))
}
