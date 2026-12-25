package uniswapv4

import (
	_ "embed"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	//go:embed sample_pool.json
	poolData string
)

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	var (
		chainID = 1
		poolEnt entity.Pool
	)
	assert.NoError(t, json.Unmarshal([]byte(poolData), &poolEnt))

	pSim, err := NewPoolSimulator(poolEnt, valueobject.ChainID(chainID))
	assert.NoError(t, err)

	tokenAmountIn := pool.TokenAmount{
		Token:  "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
		Amount: bignumber.NewBig10("15497045801"),
	}
	got, err := pSim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: tokenAmountIn.Token, Amount: *big256.FromBig(tokenAmountIn.Amount)},
		TokenOut:      "0x3b50805453023a91a8bf641e279401a0b23fa6f9",
	})
	assert.NoError(t, err)
	assert.Equal(t, bignumber.NewBig10("1070524829112273927801315"), got.TokenAmountOut.Amount.ToBig())

	pSim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: tokenAmountIn.Token, Amount: *big256.FromBig(tokenAmountIn.Amount)},
		TokenAmountOut: *got.TokenAmountOut,
		SwapInfo:       got.SwapInfo,
	})

	got, err = pSim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{
			Token:  "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48",
			Amount: *big256.FromBig(bignumber.NewBig10("15500255685")),
		},
		TokenOut: "0x3b50805453023a91a8bf641e279401a0b23fa6f9",
	})
	assert.NoError(t, err)
	assert.Equal(t, bignumber.NewBig10("871374850342807317560423"), got.TokenAmountOut.Amount.ToBig())
}

// swappingHook swaps in BeforeSwap, so the simulator must not quote it natively.
type swappingHook struct{ *BaseHook }

func (*swappingHook) CanBeforeSwap(common.Address) bool { return true }

// TestPoolSimulator_CalcAmtOutSwappingHookIsNative: a swapping hook quotes natively, so CalcAmtOut
// returns a quote, not ErrUnsupported. The engine no longer falls back to CalcAmountOut for it.
func TestPoolSimulator_CalcAmtOutSwappingHookIsNative(t *testing.T) {
	t.Parallel()
	var poolEnt entity.Pool
	assert.NoError(t, json.Unmarshal([]byte(poolData), &poolEnt))
	pSim, err := NewPoolSimulator(poolEnt, valueobject.ChainIDEthereum)
	assert.NoError(t, err)

	hooked := *pSim
	hooked.hook = &swappingHook{&BaseHook{}}
	got, err := hooked.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", Amount: *uint256.NewInt(15497045801)},
		TokenOut:      "0x3b50805453023a91a8bf641e279401a0b23fa6f9",
	})
	assert.NoError(t, err)
	assert.NotNil(t, got)
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	var (
		chainID = 42161
		poolEnt entity.Pool
	)
	assert.NoError(t, json.Unmarshal([]byte(`{"address":"0x9969d64e96abcfec89bb3816ddd6fbad39e5f510e35c49ca04cbb9ba9b6cab65","swapFee":990000,"exchange":"uniswap-v4","type":"uniswap-v4","timestamp":1764066577,"reserves":["30346","39055449087309741"],"tokens":[{"address":"0xaf88d065e77c8cc2239327c5edb3a432268e5831","symbol":"USDC","decimals":6,"swappable":true},{"address":"0xb688ba096b7bb75d7841e47163cd12d18b36a5bf","symbol":"mPendle","decimals":18,"swappable":true}],"extra":"{\"liquidity\":34426962013,\"sqrtPriceX96\":89879887344939541440282565011026845,\"tickSpacing\":19800,\"tick\":278847,\"ticks\":[{\"index\":-871200,\"liquidityGross\":34426962013,\"liquidityNet\":34426962013},{\"index\":871200,\"liquidityGross\":34426962013,\"liquidityNet\":-34426962013}]}","staticExtra":"{\"0x0\":[false,false],\"fee\":990000,\"tS\":19800,\"hooks\":\"0x0000000000000000000000000000000000000000\",\"uR\":\"0xa51afafe0263b40edaef0df8781ea9aa03e381a3\",\"pm2\":\"0x000000000022d473030f116ddee9f6b43ac78ba3\",\"mc3\":\"0xca11bde05977b3631167028862be2a173976ca11\"}","blockNumber":403938805}`), &poolEnt))

	pSim, err := NewPoolSimulator(poolEnt, valueobject.ChainID(chainID))
	assert.NoError(t, err)

	tokenAmountOut := pool.TokenAmount{
		Token:  "0xaf88d065e77c8cc2239327c5edb3a432268e5831",
		Amount: bignumber.NewBig10("15497045801"),
	}
	got, err := pSim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: tokenAmountOut.Token, Amount: *big256.FromBig(tokenAmountOut.Amount)},
		TokenOut:      "0xb688ba096b7bb75d7841e47163cd12d18b36a5bf",
	})
	assert.NoError(t, err)
	assert.Equal(t, bignumber.NewBig10("39047802574032313"), got.TokenAmountOut.Amount.ToBig())

	pSim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: tokenAmountOut.Token, Amount: *big256.FromBig(tokenAmountOut.Amount)},
		TokenAmountOut: *got.TokenAmountOut,
		SwapInfo:       got.SwapInfo,
	})

	gotOut, err := pSim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{
			Token:  "0xaf88d065e77c8cc2239327c5edb3a432268e5831",
			Amount: *big256.FromBig(bignumber.NewBig10("15500255685")),
		},
		TokenOut: "0xb688ba096b7bb75d7841e47163cd12d18b36a5bf",
	})
	assert.NoError(t, err)
	assert.Equal(t, bignumber.NewBig10("3823278233713"), gotOut.TokenAmountOut.Amount.ToBig())
}

// arcNativePoolJSON is a Uniswap v4 pool on Arc whose native-flagged token reserves at 6 decimals.
const arcNativePoolJSON = `{"address":"0x5e364d6a38b04afc4e4652bf5d4c458e4fd9582d5afd6c8e4ddf474081aa0c0b","swapFee":2500,"exchange":"uniswap-v4-fee","type":"uniswap-v4","reserves":["9648979669","492205419627613882947731456"],"tokens":[{"address":"0x3600000000000000000000000000000000000000","symbol":"USDC","decimals":6,"swappable":true},{"address":"0x5851720cbc734f21486e5aa4bdd97a6ecc29d168","symbol":"DEPEG","decimals":18,"swappable":true}],"extra":"{\"liquidity\":6442580178083530111683225,\"sqrtPriceX96\":12001678736510540164622798031039,\"tickSpacing\":200,\"tick\":100414,\"ticks\":[{\"index\":-887200,\"liquidityGross\":2058049185560336036633495,\"liquidityNet\":2058049185560336036633495},{\"index\":62200,\"liquidityGross\":4874884400914827220820801,\"liquidityNet\":4874884400914827220820801},{\"index\":69000,\"liquidityGross\":7858993796623841096902690,\"liquidityNet\":-1890775005205813344738912},{\"index\":76000,\"liquidityGross\":5109280629542760540342859,\"liquidityNet\":-858938161875267211820919},{\"index\":83000,\"liquidityGross\":2767605234221437899795102,\"liquidityNet\":-1482737233446055428726838},{\"index\":99000,\"liquidityGross\":642434000387691235534132,\"liquidityNet\":-642434000387691235534132},{\"index\":100200,\"liquidityGross\":4384530992523194075049730,\"liquidityNet\":4384530992523194075049730},{\"index\":100600,\"liquidityGross\":4384530992523194075049730,\"liquidityNet\":-4384530992523194075049730},{\"index\":123800,\"liquidityGross\":2050461230538535250501638,\"liquidityNet\":-2050461230538535250501638},{\"index\":887200,\"liquidityGross\":7587955021800786131857,\"liquidityNet\":-7587955021800786131857}]}","staticExtra":"{\"0x0\":[true,false],\"fee\":2500,\"tS\":200,\"hooks\":\"0x0000000000000000000000000000000000000000\",\"uR\":\"0x4fca4a51ab4f23a7447b3284fbd7d73289a89fb1\",\"pm2\":\"0x000000000022d473030f116ddee9f6b43ac78ba3\",\"mc3\":\"0xca11bde05977b3631167028862be2a173976ca11\"}","blockNumber":21745328}`

// TestPoolSimulator_CalcAmountOut_ArcNativeOut is a regression test for a pool whose
// native-flagged token stores its reserve at the wrapped-native address's decimals (6 on Arc,
// vs native's real 18) while the v3 tick math underneath computes amountOut at native's real
// decimals. Before the fix, comparing the two directly made every quote into the native side
// look like it exceeded the pool's reserve, failing with ErrInsufficientBalance.
func TestPoolSimulator_CalcAmountOut_ArcNativeOut(t *testing.T) {
	t.Parallel()
	var (
		chainID = valueobject.ChainIDArc
		poolEnt entity.Pool
	)
	assert.NoError(t, json.Unmarshal([]byte(arcNativePoolJSON), &poolEnt))

	pSim, err := NewPoolSimulator(poolEnt, chainID)
	assert.NoError(t, err)

	got, err := pSim.CalcAmountOut(testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{
			Token:  "0x5851720cbc734f21486e5aa4bdd97a6ecc29d168",
			Amount: bignumber.NewBig10("22054196276138829477314"),
		},
		TokenOut: "0x3600000000000000000000000000000000000000",
	})
	assert.NoError(t, err)
	assert.Positive(t, got.TokenAmountOut.Amount.Sign())
}

// TestPoolResetForTheLensIsNotSimulated: a pool reset for the lens keeps its tick and price but not
// its liquidity until its next read. Its hook allows empty ticks, so only the missing liquidity
// keeps the simulator from being built on it, and it fails rather than panics.
func TestPoolResetForTheLensIsNotSimulated(t *testing.T) {
	cfg := &Config{}
	cfg.UseLens = true
	tracker := &PoolTracker{config: cfg}

	p := entity.Pool{
		Address: "0xpool", SwapFee: 3000, Reserves: entity.PoolReserves{"0", "0"},
		Tokens:      []*entity.PoolToken{{Address: "0x1", Decimals: 18}, {Address: "0x2", Decimals: 18}},
		StaticExtra: `{"hooks":"` + liveActiveHookAddr.Hex() + `","fee":3000,"tS":60}`,
		Extra:       `{"liquidity":1,"sqrtPriceX96":79228162514264337593543950336,"tickSpacing":60,"tick":0,"ticks":[],"hX":{"a":1}}`,
	}
	_, err := NewPoolSimulator(p, 1)
	require.NoError(t, err, "the hook lets a pool without ticks be simulated")

	reset, ok := tracker.ResetPoolState(p, 100)
	require.True(t, ok)
	_, err = NewPoolSimulator(reset, 1)
	require.ErrorIs(t, err, uniswapv3.ErrNoState)
}

const (
	// valuableToken has a modest supply; hugeSupplyToken an astronomically large one: one unit of it
	// buys ~7.8e13 units of valuableToken.
	valuableToken   = "0x55d398326f99059ff775485246999027b3197955"
	hugeSupplyToken = "0xc27a719105a987b4c34116223cae8bd8f4b5def4"
)

// newHugeSupplyPool builds a bsc-like pool (fee 200000, tickSpacing 2000, no hook) whose price is
// that of sample_pool.json with deep liquidity, so 1e25 hugeSupplyToken buys ~6e38 valuableToken:
// above int128 max (2^127-1 ~ 1.7e38), which PoolManager.swap reverts on.
func newHugeSupplyPool(t *testing.T) *PoolSimulator {
	t.Helper()
	reserve := "1" + strings.Repeat("0", 60)
	liquidity := "3" + strings.Repeat("0", 38) // uint128 max is ~3.4e38
	var poolEnt entity.Pool
	require.NoError(t, json.Unmarshal([]byte(`{"address":"0x7f9fb77bfe70708e1b85573103b79c12a3f15ffa9e76f711e64e8f87ca449fc8","swapFee":200000,"exchange":"uniswap-v4","type":"uniswap-v4","reserves":["1`+strings.Repeat("0", 45)+`","`+reserve+`"],"tokens":[{"address":"`+valuableToken+`","decimals":18,"swappable":true},{"address":"`+hugeSupplyToken+`","decimals":18,"swappable":true}],"extra":"{\"liquidity\":`+liquidity+`,\"sqrtPriceX96\":8984727197791407790010,\"tickSpacing\":2000,\"tick\":-319863,\"ticks\":[{\"index\":-886000,\"liquidityGross\":`+liquidity+`,\"liquidityNet\":`+liquidity+`},{\"index\":886000,\"liquidityGross\":`+liquidity+`,\"liquidityNet\":-`+liquidity+`}]}","staticExtra":"{\"0x0\":[false,false],\"fee\":200000,\"tS\":2000,\"hooks\":\"0x0000000000000000000000000000000000000000\"}"}`), &poolEnt))
	pSim, err := NewPoolSimulator(poolEnt, valueobject.ChainIDBSC)
	require.NoError(t, err)
	return pSim
}

func TestPoolSimulator_CalcAmountOut_AmountExceedsInt128(t *testing.T) {
	t.Parallel()
	pSim := newHugeSupplyPool(t)

	got, err := nativeOut(pSim, testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: hugeSupplyToken, Amount: bignumber.TenPowInt(25)},
		TokenOut:      valuableToken,
	})
	assert.ErrorIs(t, err, ErrAmountExceedsInt128)
	assert.Nil(t, got)

	// Control: an amount whose output fits int128 quotes exactly what the v3 math gives.
	small := pool.TokenAmount{Token: hugeSupplyToken, Amount: bignumber.TenPowInt(20)}
	got, err = nativeOut(pSim, testutil.CalcAmountOutParams{TokenAmountIn: small, TokenOut: valuableToken})
	require.NoError(t, err)
	want, err := testutil.QuoteOut(pSim.PoolSimulator, testutil.CalcAmountOutParams{TokenAmountIn: small, TokenOut: valuableToken})
	require.NoError(t, err)
	assert.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
	assert.Positive(t, got.TokenAmountOut.Amount.Sign())
	assert.LessOrEqual(t, got.TokenAmountOut.Amount.CmpAbs(bignumber.MaxInt128), 0)
}

func TestPoolSimulator_CalcAmountIn_AmountExceedsInt128(t *testing.T) {
	t.Parallel()
	pSim := newHugeSupplyPool(t)

	// 1e39 valuableToken needs only ~1.6e25 hugeSupplyToken in, well inside the pool, yet reverts.
	got, err := testutil.CalcAmountInNative(pSim, testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: valuableToken, Amount: bignumber.TenPowInt(39)},
		TokenIn:        hugeSupplyToken,
	})
	assert.ErrorIs(t, err, ErrAmountExceedsInt128)
	assert.Nil(t, got)

	got, err = testutil.CalcAmountInNative(pSim, testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: valuableToken, Amount: bignumber.TenPowInt(20)},
		TokenIn:        hugeSupplyToken,
	})
	require.NoError(t, err)
	assert.Positive(t, got.TokenAmountIn.Amount.Sign())
}

func TestCheckInt128(t *testing.T) {
	t.Parallel()
	over := new(uint256.Int).Lsh(uint256.NewInt(1), 127)
	maxInt := new(uint256.Int).SubUint64(over, 1)
	assert.NoError(t, CheckInt128(new(uint256.Int), maxInt))
	assert.ErrorIs(t, CheckInt128(maxInt, over), ErrAmountExceedsInt128)
	assert.ErrorIs(t, CheckInt128(over), ErrAmountExceedsInt128)
}

func nativeOut(sim *PoolSimulator, params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	return testutil.CalcAmountOutNative(sim, params.TokenAmountIn, params.TokenOut, nil)
}
