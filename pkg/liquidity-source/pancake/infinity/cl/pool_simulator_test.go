package cl

import (
	"context"
	_ "embed"
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/shared"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	graphqlpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/graphql"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	//go:embed sample_pool.json
	poolData string
	chainID  = 1
)

func TestCalcAmountOut(t *testing.T) {
	t.Parallel()
	var poolEnt entity.Pool

	assert.NoError(t, json.Unmarshal([]byte(poolData), &poolEnt))

	pSim, err := NewPoolSimulator(poolEnt, valueobject.ChainID(chainID))
	assert.NoError(t, err)

	testutil.TestCalcAmtOutIPoolSim(t, pSim, map[int]map[int]map[string]string{
		0: {
			1: {
				"1000000000000000000": "609097871894318314148",
			},
		},
	})
}

func TestCalcAmountIn(t *testing.T) {
	t.Parallel()
	var poolEnt entity.Pool

	assert.NoError(t, json.Unmarshal([]byte(poolData), &poolEnt))

	pSim, err := NewPoolSimulator(poolEnt, valueobject.ChainID(chainID))
	assert.NoError(t, err)

	testutil.TestCalcAmountInIPoolSim(t, pSim, map[int]map[int]map[string]string{
		0: {
			1: {
				"1493000000000000":             "2450755761670",
				"267000000000000000":           "438279863432392",
				"7755000000000000000":          "12729840203389648",
				"1000000000000000000000000000": "",
			},
		},
		1: {
			0: {
				"1493000000000000":             "910145273178626178",
				"267000000000000000":           "162772667497981723083",
				"7755000000000000000":          "4733672538605327566347",
				"1000000000000000000000000000": "",
			},
		},
	})
}

func TestPancakeInfinityCL(t *testing.T) {
	t.Parallel()
	if os.Getenv("CI") != "" {
		t.Skip()
	}

	// remember setup env before running test
	rpcEndpoint := os.Getenv("BSC_RPC_ENDPOINT")
	subgraphEndpoint := os.Getenv("PANCAKE_CL_SUBGRAPH_ENDPOINT")

	config := &Config{
		ChainID:                int(valueobject.ChainIDBSC),
		DexID:                  "pancake-infinity-cl",
		SubgraphAPI:            subgraphEndpoint,
		UniversalRouterAddress: "0x5Dc88340E1c5c6366864Ee415d6034cadd1A9897",
		Permit2Address:         "0x31c2F6fcFf4F8759b3Bd5Bf0e1084A055615c768",
		Multicall3Address:      "0xcA11bde05977b3631167028862bE2a173976CA11",
		VaultAddress:           "0x238a358808379702088667322f80aC48bAd5e6c4",
		CLPoolManagerAddress:   "0xa0FfB9c1CE1Fe56963B0321B32E7A0302114058b",
		NewPoolLimit:           200,
		AllowSubgraphError:     true,
	}

	rpcClient := ethrpc.New(rpcEndpoint).
		SetMulticallContract(common.HexToAddress(config.Multicall3Address))
	subgraphClient := graphqlpkg.NewClient(config.SubgraphAPI)

	quoter := shared.NewQuoter(shared.QuoterConfig{
		QuoterAddress: "0xd0737C9762912dD34c3271197E362Aa736Df0926",
	}, rpcClient)

	poolListUpdater := NewPoolListUpdater(config, rpcClient, subgraphClient)
	require.NotNil(t, poolListUpdater)

	poolTracker := NewPoolTracker(config, rpcClient, subgraphClient)
	require.NotNil(t, poolTracker)

	pools, metadata, err := poolListUpdater.GetNewPools(context.Background(), nil)
	require.NoError(t, err)
	require.NotNil(t, pools)
	require.NotNil(t, metadata)

	numPoolsToTest := min(len(pools), 100)

	var params pool.CalcAmountOutParams
	var poolMeta PoolMetaInfo
	var quoteParams shared.QuoteExactSingleParams
	var simulator *PoolSimulator
	var simulateRes *pool.CalcAmountOutResult
	var onchainRes shared.QuoteResult
	var simulateErr, onchainErr error
	var amountIn, tmp big.Int

	hundred := big.NewInt(100)
	tenThousand := big.NewInt(10000)

	// Function to check if the difference between two amounts is within 5 bps (0.05%)
	checkAmountOutDiff := func(amount1, amount2 *big.Int) bool {
		if amount1.Cmp(amount2) == 0 {
			return true
		}
		diff := new(big.Int).Abs(new(big.Int).Sub(amount1, amount2))
		maxDiff := new(big.Int).Div(new(big.Int).Mul(amount1, bignumber.Five), tenThousand)
		return diff.Cmp(maxDiff) <= 0
	}

	for _, p := range pickRandomPools(pools, numPoolsToTest) {
		require.NotNil(t, p)

		p, err = poolTracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
		require.NoError(t, err)
		require.NotNil(t, p)

		simulator, err = NewPoolSimulator(p, valueobject.ChainID(config.ChainID))
		if simulator == nil {
			t.Logf("[%s] Failed to init Pool Simulator: %v", p.Address, err)
			continue
		}

		for i := range len(p.Tokens) {
			tokenIn := p.Tokens[i].Address
			tokenOut := p.Tokens[1-i].Address

			if len(p.Reserves[i]) < int(p.Tokens[i].Decimals) {
				continue
			}

			reserveIn := bignumber.NewBig(p.Reserves[i])

			// Calculate input amount as 1% of reserve and > 1 Gwei
			amountIn.Div(tmp.Mul(reserveIn, bignumber.One), hundred)
			if len(amountIn.String()) < int(p.Tokens[0].Decimals) {
				continue
			}

			params = pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{
					Token:  tokenIn,
					Amount: &amountIn,
				},
				TokenOut: tokenOut,
			}

			// Calculate amount out offchain
			simulateRes, simulateErr = simulator.CalcAmountOut(params)

			poolMeta = simulator.GetMetaInfo(tokenIn, tokenOut).(PoolMetaInfo)

			quoteParams = shared.QuoteExactSingleParams{
				PoolKey: shared.PoolKey{
					Currency0: lo.Ternary(valueobject.IsWrappedNative(p.Tokens[0].Address, valueobject.ChainIDBSC),
						valueobject.AddrZero, common.HexToAddress(p.Tokens[0].Address)),
					Currency1: lo.Ternary(valueobject.IsWrappedNative(p.Tokens[1].Address, valueobject.ChainIDBSC),
						valueobject.AddrZero, common.HexToAddress(p.Tokens[1].Address)),
					Hooks:       poolMeta.HookAddress,
					PoolManager: poolMeta.PoolManager,
					Fee:         big.NewInt(int64(poolMeta.Fee)),
					Parameters:  common.HexToHash(poolMeta.Parameters),
				},
				ZeroForOne:  i == 0,
				ExactAmount: &amountIn,
				HookData:    poolMeta.HookData,
			}

			// Calculate amount out onchain
			onchainRes, onchainErr = quoter.QuoteExactInputSingle(context.Background(), quoteParams, p.BlockNumber)

			require.Equal(t, simulateErr == nil, onchainErr == nil, fmt.Sprintf("%s : output mismatch", p.Address), quoteParams, p.BlockNumber, simulateErr, onchainErr)

			if simulateRes != nil && onchainRes.AmountOut != nil {
				require.True(t, checkAmountOutDiff(simulateRes.TokenAmountOut.Amount, onchainRes.AmountOut),
					fmt.Sprintf("[%s] expected amount out is %v but got %v", p.Address, simulateRes.TokenAmountOut.Amount, onchainRes.AmountOut))
			}
		}
	}
}

func pickRandomPools(pools []entity.Pool, n int) []entity.Pool {
	r := rand.New(rand.NewSource(time.Now().UnixNano()))

	indices := make(map[int]struct{}, n)
	selected := make([]entity.Pool, 0, n)
	for len(selected) < n {
		idx := r.Intn(len(pools))
		if _, exists := indices[idx]; !exists {
			indices[idx] = struct{}{}
			selected = append(selected, pools[idx])
		}
	}
	return selected
}

// emptyTicksHook allows a pool without ticks, as the stable hook does.
type emptyTicksHook struct{ *BaseHook }

func (*emptyTicksHook) AllowEmptyTicks() bool { return true }

var emptyTicksHookAddr = common.HexToAddress("0x00000000000000000000000000000000000e0071")

var _ = RegisterHooksFactory(func(param *HookParam) Hook {
	return &emptyTicksHook{NewBaseHook(valueobject.ExchangePancakeInfinityCL, param)}
}, emptyTicksHookAddr)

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
		StaticExtra: `{"hooks":"` + emptyTicksHookAddr.Hex() + `","fee":3000,"tS":60}`,
		Extra:       `{"liquidity":1,"sqrtPriceX96":79228162514264337593543950336,"tickSpacing":60,"tick":0,"ticks":[]}`,
	}
	_, err := NewPoolSimulator(p, 56)
	require.NoError(t, err, "the hook lets a pool without ticks be simulated")

	reset, ok := tracker.ResetPoolState(p, 100)
	require.True(t, ok)
	_, err = NewPoolSimulator(reset, 56)
	require.ErrorIs(t, err, uniswapv3.ErrNoState)
}

// newInt128Pool has deep liquidity at the sample_pool.json price, so 1e25 token1 buys ~7e38 token0, more than int128.
func newInt128Pool(t *testing.T) *PoolSimulator {
	t.Helper()
	liquidity := "3" + strings.Repeat("0", 38) // uint128 max is ~3.4e38
	var poolEnt entity.Pool
	require.NoError(t, json.Unmarshal([]byte(`{"address":"0x752e76950f6167b8dbb0495b957d264d61724dfa26e3dd6fad1ba820862ce9cf","swapFee":3000,"exchange":"pancake-infinity-cl","type":"pancake-infinity-cl","reserves":["1`+strings.Repeat("0", 45)+`","1`+strings.Repeat("0", 60)+`"],"tokens":[{"address":"0xbb4cdb9cbd36b01bd1cbaebf2de08d9173bc095c","decimals":18,"swappable":true},{"address":"0x55d398326f99059ff775485246999027b3197955","decimals":18,"swappable":true}],"extra":"{\"liquidity\":`+liquidity+`,\"sqrtPriceX96\":8984727197791407790010,\"tickSpacing\":2000,\"tick\":-319863,\"ticks\":[{\"index\":-886000,\"liquidityGross\":`+liquidity+`,\"liquidityNet\":`+liquidity+`},{\"index\":886000,\"liquidityGross\":`+liquidity+`,\"liquidityNet\":-`+liquidity+`}]}","staticExtra":"{\"hsp\":false,\"0x0\":[false,false],\"fee\":3000,\"params\":\"0x\",\"tS\":2000,\"pm\":\"0x0000000000000000000000000000000000000000\",\"hooks\":\"0x0000000000000000000000000000000000000000\",\"p2\":\"0x0000000000000000000000000000000000000000\",\"vault\":\"0x0000000000000000000000000000000000000000\",\"m3\":\"0x0000000000000000000000000000000000000000\"}"}`), &poolEnt))
	pSim, err := NewPoolSimulator(poolEnt, valueobject.ChainID(chainID))
	require.NoError(t, err)
	return pSim
}

// TestAmountExceedsInt128: PancakeInfinityVault.swap casts both swap amounts to int128 like
// PoolManager.swap, so a swap returning more than 2^127-1 reverts and must not be quoted. The
// pool here has deep liquidity at the sample_pool.json price, so 1e25 token1 buys ~7e38 token0.
func TestAmountExceedsInt128(t *testing.T) {
	t.Parallel()
	pSim := newInt128Pool(t)

	got, err := nativeOut(pSim, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0x55d398326f99059ff775485246999027b3197955", Amount: bignumber.TenPowInt(25)},
		TokenOut:      "0xbb4cdb9cbd36b01bd1cbaebf2de08d9173bc095c",
	})
	assert.ErrorIs(t, err, ErrAmountExceedsInt128)
	assert.Nil(t, got)

	got, err = nativeOut(pSim, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0x55d398326f99059ff775485246999027b3197955", Amount: bignumber.TenPowInt(20)},
		TokenOut:      "0xbb4cdb9cbd36b01bd1cbaebf2de08d9173bc095c",
	})
	require.NoError(t, err, "a swap whose output fits int128 still quotes")
	assert.Positive(t, got.TokenAmountOut.Amount.Sign())
	assert.LessOrEqual(t, got.TokenAmountOut.Amount.CmpAbs(bignumber.MaxInt128), 0)

	gotIn, err := testutil.CalcAmountInNative(pSim, pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: "0xbb4cdb9cbd36b01bd1cbaebf2de08d9173bc095c", Amount: bignumber.TenPowInt(39)},
		TokenIn:        "0x55d398326f99059ff775485246999027b3197955",
	})
	assert.ErrorIs(t, err, ErrAmountExceedsInt128)
	assert.Nil(t, gotIn)
}

func nativeOut(sim *PoolSimulator, params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return testutil.CalcAmountOutNative(sim, params.TokenAmountIn, params.TokenOut, nil)
}
