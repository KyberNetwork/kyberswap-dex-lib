package deli

import (
	"os"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

var (
	cpEntityPool entity.Pool
	_            = json.Unmarshal([]byte(`{"address":"0xb10b10215cb7e7ddf94ad812a427c6c99929b3f73b278604280c1a00b1f1bb9a","swapFee":1000,"exchange":"uniswap-v4","type":"uniswap-v4","timestamp":1761323571,"reserves":["380000000000000000","450000"],"tokens":[{"address":"0x4e74d4db6c0726ccded4656d0bce448876bb4c7a","symbol":"wBLT","decimals":18,"swappable":true},{"address":"0x833589fcd6edb6e08f4c7c32d4f71b54bda02913","symbol":"USDC","decimals":6,"swappable":true}],"extra":"{\"liquidity\":0,\"sqrtPriceX96\":79228162514264337593543950336,\"tickSpacing\":1,\"tick\":0,\"ticks\":[]}","staticExtra":"{\"0x0\":[false,false],\"fee\":1000,\"tS\":1,\"hooks\":\"0x00c9da9abc5303219ead3cf0307b5a8a7644bac8\",\"uR\":\"0x6ff5693b99212da76ad316178a184ab56d299b43\",\"pm2\":\"0x000000000022d473030f116ddee9f6b43ac78ba3\",\"mc3\":\"0xca11bde05977b3631167028862be2a173976ca11\"}","blockNumber":37267112}`),
		&cpEntityPool)
	cpPoolSim = lo.Must(uniswapv4.NewPoolSimulator(cpEntityPool, 8453))
)

func TestCP_Track(t *testing.T) {
	t.Parallel()
	if os.Getenv("CI") != "" {
		t.Skip()
	}

	var extra uniswapv4.Extra
	var staticExtra uniswapv4.StaticExtra
	require.NoError(t, json.Unmarshal([]byte(cpEntityPool.Extra), &extra))
	require.NoError(t, json.Unmarshal([]byte(cpEntityPool.StaticExtra), &staticExtra))
	hookParam := &uniswapv4.HookParam{
		RpcClient:   ethrpc.New("https://base-rpc.kyberswap.com"),
		Pool:        &cpEntityPool,
		HookAddress: staticExtra.HooksAddress,
	}
	hook, ok := uniswapv4.GetHook(staticExtra.HooksAddress, hookParam)
	require.True(t, ok)

	reserves, err := hook.GetReserves(ctx, hookParam)
	require.NoError(t, err)
	t.Log(reserves)
}

func TestCPCalcAmountOut(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmtOutIPoolSim(t, cpPoolSim, map[int]map[int]map[string]string{
		0: {
			1: {
				"3758651075753225": "4403",
				"3800000000000000": "4451",
			},
		},
		1: {
			0: {
				"4451": "3718123998780767",
				"4500": "3758651075753225",
			},
		},
	})
}

func Test_CP_CloneState_UpdateState(t *testing.T) {
	cloned := cpPoolSim.CloneState()
	tokenAmountIn := pool.TokenAmt{
		Token:  "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913",
		Amount: *uint256.MustFromDecimal("4451"),
	}
	tokenOut := "0x4e74d4db6c0726ccded4656d0bce448876bb4c7a"
	result, err := cpPoolSim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: tokenAmountIn,
		TokenOut:      tokenOut,
	})
	require.NoError(t, err)
	assert.Equal(t, "3718123998780767", result.TokenAmountOut.Amount.Dec())
	cloned.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  tokenAmountIn,
		TokenAmountOut: *result.TokenAmountOut,
		SwapInfo:       result.SwapInfo,
	})

	result, err = cpPoolSim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: tokenAmountIn,
		TokenOut:      tokenOut,
	})
	require.NoError(t, err)
	assert.Equal(t, "3718123998780767", result.TokenAmountOut.Amount.Dec())

	result, err = cloned.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: tokenAmountIn,
		TokenOut:      tokenOut,
	})
	require.NoError(t, err)
	assert.Equal(t, "3645997708673420", result.TokenAmountOut.Amount.Dec())
}

// Fork-verified (Base, protocol fee 500/1000 set on the pool, same-block V4Quoter, reserves
// 3e17/340000): the hook prices with key.fee (1000) and the protocol fee never applies, because the
// hook consumes the whole specified amount. Pool.SwapFee (1999) must not be used as the hook fee.
func TestCPCalcAmountOut_ProtocolFee(t *testing.T) {
	t.Parallel()
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(`{"address":"0xb10b10215cb7e7ddf94ad812a427c6c99929b3f73b278604280c1a00b1f1bb9a","swapFee":1999,"exchange":"uniswap-v4","type":"uniswap-v4","reserves":["300000000000000000","340000"],"tokens":[{"address":"0x4e74d4db6c0726ccded4656d0bce448876bb4c7a","decimals":18,"swappable":true},{"address":"0x833589fcd6edb6e08f4c7c32d4f71b54bda02913","decimals":6,"swappable":true}],"extra":"{\"liquidity\":0,\"sqrtPriceX96\":79228162514264337593543950336,\"tickSpacing\":1,\"tick\":0,\"ticks\":[],\"pF\":16779265000}","staticExtra":"{\"0x0\":[false,false],\"fee\":1000,\"tS\":1,\"hooks\":\"0x00c9da9abc5303219ead3cf0307b5a8a7644bac8\"}"}`), &p))
	sim, err := uniswapv4.NewPoolSimulator(p, 8453)
	require.NoError(t, err)
	testutil.TestCalcAmtOutIPoolSim(t, sim, map[int]map[int]map[string]string{
		0: {1: {"10000000000000007": "10957", "3333333333333333": "3732"}},
		1: {0: {"20001": "16651711386577934", "7777": "6702050514688587"}},
	})
}

// V4Quoter quoteExactInput at Base block 67727184: back and forth through one pool. The hook sends the wBLT fee
// to its fee processor, so each swap leaves the reserves without it.
const cpBMXPool = `{"address":"0xa900d06df8073e50a50971720d6d3470d00e64198da3b03c82388f247e0d13c1","swapFee":8000,"exchange":"uniswap-v4-deli","type":"uniswap-v4","reserves":["206027661678316108685","9004442536020452122505"],"tokens":[{"address":"0x4e74d4db6c0726ccded4656d0bce448876bb4c7a","decimals":18,"swappable":true},{"address":"0x548f93779fbc992010c07467cbaf329dd5f059b7","decimals":18,"swappable":true}],"extra":"{\"liquidity\":0,\"sqrtPriceX96\":79228162514264337593543950336,\"tickSpacing\":1,\"tick\":0,\"ticks\":[]}","staticExtra":"{\"0x0\":[false,false],\"fee\":8000,\"tS\":1,\"hooks\":\"0x95afbc0fccf974b41380f24e562f15b6dd90fac8\"}"}`

// The same at block 69867300, with wBLT as token1.
const cpBNKRPool = `{"address":"0x8368e7746c42e25d4ee4c89d6c8702d85c3d1d0f030b94b070590a3f496daa6e","swapFee":8000,"exchange":"uniswap-v4-deli","type":"uniswap-v4","reserves":["20430894456871102990766696","12924547489985106854747"],"tokens":[{"address":"0x22af33fe49fd1fa80c7149773dde5890d3c76f3b","decimals":18,"swappable":true},{"address":"0x4e74d4db6c0726ccded4656d0bce448876bb4c7a","decimals":18,"swappable":true}],"extra":"{\"liquidity\":0,\"sqrtPriceX96\":79228162514264337593543950336,\"tickSpacing\":1,\"tick\":0,\"ticks\":[]}","staticExtra":"{\"0x0\":[false,false],\"fee\":8000,\"tS\":1,\"hooks\":\"0x95afbc0fccf974b41380f24e562f15b6dd90fac8\"}"}`

func newCPPool(t *testing.T, data string) (*uniswapv4.PoolSimulator, [2]string) {
	t.Helper()
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(data), &p))
	sim, err := uniswapv4.NewPoolSimulator(p, 8453)
	require.NoError(t, err)
	return sim, [2]string{p.Tokens[0].Address, p.Tokens[1].Address}
}

func TestCP_BackAndForthMatchesQuoter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		pool  string
		first int
		in    string
		hops  []string // the path's output after 2 and 3 swaps
	}{
		{cpBMXPool, 0, "206027661678316", []string{"202744406470788", "8790051646832462"}},
		{cpBMXPool, 0, "20603384250816645816", []string{"20289697867584293244", "801378724969517697222"}},
		{cpBMXPool, 0, "1854251221409123439642", []string{"1837924267076532217584", "8090230102814445765288"}},
		{cpBMXPool, 1, "9004442536020452", []string{"8860947951861760", "201122251692978"}},
		{cpBMXPool, 1, "900471266929653273606", []string{"887994972965500080445", "18310798254128374592"}},
		{cpBMXPool, 1, "81040081873051965327518", []string{"80968202669138952372598", "183644016511189814032"}},
		{cpBNKRPool, 0, "20430894456871102990766", []string{"20105788333659485438237", "12604428882620270256"}},
		{cpBNKRPool, 0, "2918699208124443284395242", []string{"2880445053512191609558203", "1580242369387286292488"}},
		{cpBNKRPool, 1, "12924547489985106854", []string{"12718682736622148080", "19925172446747337226648"}},
		{cpBNKRPool, 1, "1846363927140729550678", []string{"1818746273903833506017", "2502680797285765216897852"}},
	} {
		base, tokens := newCPPool(t, tc.pool)
		sim := base.CloneState()
		amount := *uint256.MustFromDecimal(tc.in)
		for hop := range 3 {
			in := pool.TokenAmt{Token: tokens[(tc.first+hop)%2], Amount: amount}
			result, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: tokens[(tc.first+hop+1)%2]})
			require.NoError(t, err)
			amount = result.TokenAmountOut.Amount
			if hop > 0 {
				assert.Equal(t, tc.hops[hop-1], amount.Dec(), "in %s, swap %d", tc.in, hop+1)
			}
			sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *result.TokenAmountOut, SwapInfo: result.SwapInfo})
		}
	}
}

// One quote can be applied to several clones.
func TestCP_UpdateBalanceKeepsSwapInfo(t *testing.T) {
	t.Parallel()
	base, tokens := newCPPool(t, cpBMXPool)
	in := pool.TokenAmt{Token: tokens[0], Amount: *uint256.MustFromDecimal("1000000000000000000")}
	result, err := base.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: tokens[1]})
	require.NoError(t, err)
	var next [2]string
	for i := range next {
		sim := base.CloneState()
		sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *result.TokenAmountOut, SwapInfo: result.SwapInfo})
		r, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: tokens[1]})
		require.NoError(t, err)
		next[i] = r.TokenAmountOut.Amount.Dec()
	}
	assert.Equal(t, next[0], next[1])
}

// CalcAmountIn returns the smallest input whose exact-input swap pays the amount out.
func TestCPCalcAmountIn(t *testing.T) {
	t.Parallel()
	for _, data := range []string{cpBMXPool, cpBNKRPool} {
		base, tokens := newCPPool(t, data)
		for first := range 2 {
			in, out := tokens[first], tokens[1-first]
			for _, want := range []string{"1", "12345", "4120553233566322173", "200000000000000000000"} {
				wantOut := *uint256.MustFromDecimal(want)
				got, err := base.CalcAmtIn(pool.CalcAmtInParams{
					TokenAmountOut: pool.TokenAmt{Token: out, Amount: wantOut}, TokenIn: in})
				require.NoError(t, err)
				amountIn := got.TokenAmountIn.Amount
				var less uint256.Int
				less.SubUint64(&amountIn, 1)
				quote := func(amount uint256.Int) *pool.CalcAmtOutResult {
					r, err := base.CalcAmtOut(pool.CalcAmtOutParams{
						TokenAmountIn: pool.TokenAmt{Token: in, Amount: amount}, TokenOut: out})
					require.NoError(t, err)
					return r
				}
				exact := quote(amountIn)
				assert.GreaterOrEqual(t, exact.TokenAmountOut.Amount.Cmp(&wantOut), 0, want)
				_, err = base.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: in, Amount: less}, TokenOut: out})
				if want == "1" {
					assert.ErrorIs(t, err, ErrZeroAmountOut)
				} else {
					require.NoError(t, err)
					assert.Negative(t, quote(less).TokenAmountOut.Amount.Cmp(&wantOut), want)
				}
				// both leave the pool in the same state
				assert.Equal(t, exact.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo, got.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo)
			}
			_, err := base.CalcAmtIn(pool.CalcAmtInParams{
				TokenAmountOut: pool.TokenAmt{Token: out, Amount: base.GetReserves()[1-first]}, TokenIn: in})
			assert.ErrorIs(t, err, ErrInsufficientLiquidity)
		}
	}
}

func TestCP_NoLiquidity(t *testing.T) {
	t.Parallel()
	zero, some := new(uint256.Int), uint256.NewInt(5)
	for _, reserves := range [][2]*uint256.Int{{zero, some}, {some, zero}, {zero, zero}} {
		hook := &ConstantProductHook{FeeTier: uint256.NewInt(8000), Reserves: reserves}
		for _, calcOut := range []bool{true, false} {
			_, err := hook.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: calcOut, ZeroForOne: true, AmountSpecified: uint256.NewInt(3)})
			assert.ErrorIs(t, err, ErrInsufficientLiquidity)
		}
	}
}

// DeliHookConstantProduct accepts a dynamic-fee key, whose swaps then revert on 1e6 - fee, and its math is checked.
func TestCP_RefusesWhatTheHookReverts(t *testing.T) {
	t.Parallel()
	e18 := uint256.NewInt(1e18)
	e36 := new(uint256.Int).Mul(e18, e18)
	times := func(x *uint256.Int, n uint64) *uint256.Int { return new(uint256.Int).Mul(x, uint256.NewInt(n)) }
	for name, tc := range map[string]struct {
		fee      uint64
		reserves [2]*uint256.Int
		amount   *uint256.Int
		calcOut  []bool
		err      error
	}{
		"dynamic fee":        {0x800000, [2]*uint256.Int{times(e18, 1000), times(e18, 3000)}, times(e18, 900), []bool{true, false}, ErrInvalidFee},
		"whole fee":          {1_000_000, [2]*uint256.Int{times(e18, 1000), times(e18, 3000)}, e18, []bool{true, false}, ErrInvalidFee},
		"product overflow":   {3000, [2]*uint256.Int{e36, e36}, times(e36, 170), []bool{true}, ErrOverflow},
		"reserve overflow":   {3000, [2]*uint256.Int{times(e36, 300), e18}, times(e36, 50), []bool{true}, ErrOverflow},
		"exact-in of zero":   {3000, [2]*uint256.Int{times(e18, 1000), times(e18, 3000)}, new(uint256.Int), []bool{true}, ErrZeroAmountOut},
		"output rounds to 0": {3000, [2]*uint256.Int{times(e18, 3000), times(e18, 1)}, uint256.NewInt(1), []bool{true}, ErrZeroAmountOut},
	} {
		hook := &ConstantProductHook{FeeTier: uint256.NewInt(tc.fee), isWBLTToken0: true,
			Reserves: tc.reserves}
		for _, calcOut := range tc.calcOut {
			_, err := hook.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: calcOut, ZeroForOne: true, AmountSpecified: tc.amount})
			assert.ErrorIs(t, err, tc.err, "%s, calcOut %v", name, calcOut)
		}
	}
}
