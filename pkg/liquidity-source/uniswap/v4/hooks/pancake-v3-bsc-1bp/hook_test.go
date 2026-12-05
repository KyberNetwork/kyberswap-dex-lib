package pancakev3bsc1bp

import (
	"bytes"
	"context"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/msgpack/v5"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	utilabi "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type quoteCase struct {
	ZeroForOne bool
	Amount     string
	Output     string
	MultiTick  bool `json:"MultiTick,omitempty"`
}

type exactOutCase struct {
	ZeroForOne bool
	AmountOut  string
	AmountIn   string
	MultiTick  bool `json:"MultiTick,omitempty"`
}

type fixture struct {
	Name           string
	Pool           entity.Pool
	StaticExtra    json.RawMessage
	Extra          json.RawMessage
	Quotes         []quoteCase
	ExactOutQuotes []exactOutCase
}

func readFixtures(t *testing.T) []fixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/bsc.json")
	require.NoError(t, err)
	var fixtures []fixture
	require.NoError(t, json.Unmarshal(raw, &fixtures))
	require.NotEmpty(t, fixtures)
	for i := range fixtures {
		fixtures[i].Pool.StaticExtra = string(fixtures[i].StaticExtra)
		fixtures[i].Pool.Extra = string(fixtures[i].Extra)
	}
	return fixtures
}

func (f fixture) hook(t *testing.T) *Hook {
	t.Helper()
	var wrapper uniswapv4.Extra
	require.NoError(t, json.Unmarshal(f.Extra, &wrapper))
	hook, ok := uniswapv4.GetHook(HookAddress, &uniswapv4.HookParam{
		Cfg:       &uniswapv4.Config{ChainID: valueobject.ChainIDBSC},
		HookExtra: uniswapv4.HookExtra(wrapper.HookExtra),
	})
	require.True(t, ok)
	return hook.(*Hook)
}

func mustBig(t *testing.T, s string) *big.Int {
	t.Helper()
	n, ok := new(big.Int).SetString(s, 10)
	require.True(t, ok, "invalid integer %q", s)
	return n
}

func (q quoteCase) params(t *testing.T, tokens []string) pool.CalcAmountOutParams {
	t.Helper()
	in, out := 0, 1
	if !q.ZeroForOne {
		in, out = 1, 0
	}
	return pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokens[in], Amount: mustBig(t, q.Amount)},
		TokenOut:      tokens[out],
	}
}

func (q exactOutCase) params(t *testing.T, tokens []string) pool.CalcAmountInParams {
	t.Helper()
	in, out := 0, 1
	if !q.ZeroForOne {
		in, out = 1, 0
	}
	return pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: tokens[out], Amount: mustBig(t, q.AmountOut)},
		TokenIn:        tokens[in],
	}
}

func TestBSCQuotes(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDBSC)
			require.NoError(t, err)
			require.Equal(t, valueobject.ExchangeUniswapV4PancakeV3Bsc1bp, sim.GetExchange())

			tokens := sim.GetTokens()
			multiTickSeen := false
			for _, q := range f.Quotes {
				params := q.params(t, tokens)
				result, err := sim.CalcAmountOut(params)
				require.NoError(t, err, "%+v", q)
				require.Equal(t, q.Output, result.TokenAmountOut.Amount.String(), "%+v", q)
				require.Zero(t, result.RemainingTokenAmountIn.Amount.Sign())
				require.GreaterOrEqual(t, result.Gas, int64(baseGas))
				if q.MultiTick {
					require.Greater(t, result.Gas, int64(baseGas), "expected multi-tick crossing gas for %+v", q)
					multiTickSeen = true
				}
			}
			require.True(t, multiTickSeen, "fixture %s must include at least one multi-tick swap", f.Name)

			meta := sim.GetMetaInfo(tokens[0], tokens[1]).(uniswapv4.PoolMetaInfo)
			require.Equal(t, f.Pool.BlockNumber, meta.BlockNumber)
			require.Equal(t, HookAddress, meta.HookAddress)
			require.Empty(t, meta.HookData)
		})
	}
}

func TestBSCExactOutQuotes(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDBSC)
			require.NoError(t, err)

			tokens := sim.GetTokens()
			multiTickSeen := false
			for _, q := range f.ExactOutQuotes {
				params := q.params(t, tokens)
				result, err := sim.CalcAmountIn(params)
				require.NoError(t, err, "%+v", q)
				require.Equal(t, q.AmountIn, result.TokenAmountIn.Amount.String(), "%+v", q)
				require.Zero(t, result.RemainingTokenAmountOut.Amount.Sign())
				require.GreaterOrEqual(t, result.Gas, int64(baseGas))
				if q.MultiTick {
					require.Greater(t, result.Gas, int64(baseGas), "expected multi-tick crossing gas for %+v", q)
					multiTickSeen = true
				}
			}
			require.True(t, multiTickSeen, "fixture %s must include at least one multi-tick exact-out swap", f.Name)
		})
	}
}

func TestCalcAmountIn(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			// Clear Uniswap v4 protocol fees for the CalcAmountOut(CalcAmountIn(x)) round-trip
			// check: v4 charges protocol fee on input for exact-out and on output for exact-in,
			// which intentionally differs on high-price-impact swaps. Non-zero protocol fees are
			// verified to 0 wei against live on-chain quotes in TestBSCQuotes / TestBSCExactOutQuotes
			// and TestProtocolFeeQuotes.
			var wrapper uniswapv4.Extra
			require.NoError(t, json.Unmarshal(f.Extra, &wrapper))
			var hx Extra
			require.NoError(t, json.Unmarshal(wrapper.HookExtra, &hx))
			hx.ProtocolFee = [2]uint32{}
			hxBytes, err := json.Marshal(&hx)
			require.NoError(t, err)
			wrapper.HookExtra = hxBytes
			extraBytes, err := json.Marshal(&wrapper)
			require.NoError(t, err)

			p := f.Pool
			p.Extra = string(extraBytes)
			sim, err := uniswapv4.NewPoolSimulator(p, valueobject.ChainIDBSC)
			require.NoError(t, err)
			testutil.TestCalcAmountIn(t, sim, 16)
		})
	}
}

func TestUpdateBalanceAndClone(t *testing.T) {
	t.Parallel()
	f := readFixtures(t)[0]
	original, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDBSC)
	require.NoError(t, err)

	sim := original.CloneState()
	params := f.Quotes[len(f.Quotes)-1].params(t, sim.GetTokens())

	first, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	repeated, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	require.Equal(t, first, repeated)

	effects := first.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo.(swapState)
	require.NotEqual(t, f.hook(t).State.SqrtPriceX96, effects.SqrtPriceX96)

	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  params.TokenAmountIn,
		TokenAmountOut: *first.TokenAmountOut,
		SwapInfo:       first.SwapInfo,
	})
	require.Equal(t, effects.Reserves[0].ToBig(), sim.GetReserves()[0])
	require.Equal(t, effects.Reserves[1].ToBig(), sim.GetReserves()[1])
	outIdx := 1
	if !f.Quotes[len(f.Quotes)-1].ZeroForOne {
		outIdx = 0
	}
	// The backing pool paid gross > netOut because of the 1 bp author fee.
	require.Negative(t, first.TokenAmountOut.Amount.Cmp(new(big.Int).Sub(original.GetReserves()[outIdx], sim.GetReserves()[outIdx])))

	second, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	require.Negative(t, second.TokenAmountOut.Amount.Cmp(first.TokenAmountOut.Amount))

	// Original must remain untouched after clone mutation.
	unchanged, err := original.CalcAmountOut(params)
	require.NoError(t, err)
	require.Equal(t, first, unchanged)

	// Verify UpdateBalance also works cleanly for CalcAmountIn on an independent clone.
	simIn := original.CloneState()
	inParams := f.ExactOutQuotes[len(f.ExactOutQuotes)-1].params(t, simIn.GetTokens())
	resIn, err := simIn.(pool.IPoolExactOutSimulator).CalcAmountIn(inParams)
	require.NoError(t, err)
	effectsIn := resIn.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo.(swapState)
	simIn.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  *resIn.TokenAmountIn,
		TokenAmountOut: inParams.TokenAmountOut,
		SwapInfo:       resIn.SwapInfo,
	})
	require.Equal(t, effectsIn.Reserves[0].ToBig(), simIn.GetReserves()[0])
	require.Equal(t, effectsIn.Reserves[1].ToBig(), simIn.GetReserves()[1])
	// Original still untouched.
	unchangedAfterIn, err := original.CalcAmountOut(params)
	require.NoError(t, err)
	require.Equal(t, first, unchangedAfterIn)
}

func TestProtocolFeeQuotes(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			baseHook := f.hook(t)
			baseHook.ProtocolFee = [2]uint32{}
			pfHook := baseHook.CloneState().(*Hook)
			pfHook.ProtocolFee = [2]uint32{2500, 6000}

			for _, q := range f.Quotes {
				in := uint256.MustFromDecimal(q.Amount)
				noPF, _, _, _, err := baseHook.quoteExactIn(q.ZeroForOne, *in)
				require.NoError(t, err)

				withPF, _, _, _, err := pfHook.quoteExactIn(q.ZeroForOne, *in)
				require.NoError(t, err)

				inIdx := 0
				if !q.ZeroForOne {
					inIdx = 1
				}
				// ProtocolFees._calculateProtocolFeeAmount(pf, true, noPF) = ceil(noPF * pf / 1e6)
				pf := uint64(pfHook.ProtocolFee[inIdx])
				expectedFee := new(big.Int).Mul(noPF.ToBig(), big.NewInt(int64(pf)))
				expectedFee.Add(expectedFee, big.NewInt(pipsDenominator-1))
				expectedFee.Div(expectedFee, big.NewInt(pipsDenominator))
				expectedOut := new(big.Int).Sub(noPF.ToBig(), expectedFee)
				require.Equal(t, expectedOut.String(), withPF.Dec())
			}

			for _, q := range f.ExactOutQuotes {
				out := uint256.MustFromDecimal(q.AmountOut)
				noPF, _, _, _, err := baseHook.quoteExactOut(q.ZeroForOne, *out)
				require.NoError(t, err)

				withPF, _, _, _, err := pfHook.quoteExactOut(q.ZeroForOne, *out)
				require.NoError(t, err)

				inIdx := 0
				if !q.ZeroForOne {
					inIdx = 1
				}
				// ProtocolFees._calculateProtocolFeeAmount(pf, false, noPF) = ceil(noPF * pf / (1e6 - pf))
				pf := uint64(pfHook.ProtocolFee[inIdx])
				denom := int64(pipsDenominator - pf)
				expectedFee := new(big.Int).Mul(noPF.ToBig(), big.NewInt(int64(pf)))
				expectedFee.Add(expectedFee, big.NewInt(denom-1))
				expectedFee.Div(expectedFee, big.NewInt(denom))
				expectedIn := new(big.Int).Add(noPF.ToBig(), expectedFee)
				require.Equal(t, expectedIn.String(), withPF.Dec())
			}
		})
	}
}

func TestInvalidInputsAndState(t *testing.T) {
	t.Parallel()
	f := readFixtures(t)[0]
	hook := f.hook(t)

	// Nil params must fail safely without panic.
	_, err := hook.BeforeSwap(nil)
	require.ErrorIs(t, err, ErrInvalidAmount)

	for _, invalid := range []*big.Int{nil, big.NewInt(0), big.NewInt(-1), new(big.Int).Lsh(big.NewInt(1), 127)} {
		_, err := hook.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: invalid})
		require.ErrorIs(t, err, ErrInvalidAmount)
		_, err = hook.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: false, ZeroForOne: true, AmountSpecified: invalid})
		require.ErrorIs(t, err, ErrInvalidAmount)
	}

	// Exceeding reserve on exact-out must fail with ErrInsufficientLiquidity.
	_, err = hook.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut:         false,
		ZeroForOne:      true,
		AmountSpecified: new(big.Int).Add(hook.State.Reserves[1].ToBig(), big.NewInt(1)),
	})
	require.ErrorIs(t, err, ErrInsufficientLiquidity)

	// Missing pool config must fail with ErrInvalidState.
	empty := &Hook{}
	_, err = empty.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut:         true,
		ZeroForOne:      true,
		AmountSpecified: big.NewInt(1_000_000_000_000_000_000),
	})
	require.ErrorIs(t, err, ErrInvalidState)

	// Out-of-bounds FeePips, Fee, Liquidity, Tick, SqrtPriceX96 must fail with ErrInvalidState.
	badFeePips := hook.CloneState().(*Hook)
	badFeePips.FeePips = maxAuthorFeePips + 1
	_, err = badFeePips.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(1_000_000_000_000_000_000)})
	require.ErrorIs(t, err, ErrInvalidState)

	badFee := hook.CloneState().(*Hook)
	badFee.Fee = uint32(uniswapv3.FeeMax)
	_, err = badFee.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(1_000_000_000_000_000_000)})
	require.ErrorIs(t, err, ErrInvalidState)

	badLiq := hook.CloneState().(*Hook)
	badLiq.State.Liquidity.SetOne()
	badLiq.State.Liquidity.Lsh(&badLiq.State.Liquidity, 128)
	_, err = badLiq.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(1_000_000_000_000_000_000)})
	require.ErrorIs(t, err, ErrInvalidState)

	badTick := hook.CloneState().(*Hook)
	badTick.State.Tick = uniswapv3.MaxTick + 1
	_, err = badTick.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(1_000_000_000_000_000_000)})
	require.ErrorIs(t, err, ErrInvalidState)

	badSqrt := hook.CloneState().(*Hook)
	badSqrt.State.SqrtPriceX96 = *uniswapv3.MaxSqrtRatioU256
	_, err = badSqrt.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(1_000_000_000_000_000_000)})
	require.ErrorIs(t, err, ErrInvalidState)

	// Drained pool with no initialized ticks must fail cleanly instead of quoting stale liquidity.
	drained := hook.CloneState().(*Hook)
	drained.Ticks = nil
	drained.tickSqrtPrices = nil
	drained.State.Liquidity.Clear()
	_, err = drained.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(1_000_000_000_000_000_000)})
	require.ErrorIs(t, err, ErrInvalidState)
	_, err = drained.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: false, ZeroForOne: true, AmountSpecified: big.NewInt(1_000_000_000_000_000_000)})
	require.ErrorIs(t, err, ErrInvalidState)

	// Exact tick-boundary state (tick = k-1, sqrtPriceX96 = sqrtRatio(k)) after a zero-for-one swap must remain quotable.
	boundaryHook := hook.CloneState().(*Hook)
	boundaryTick := boundaryHook.State.Tick
	require.NoError(t, uniswapv3.GetSqrtRatioAtTick(boundaryTick+1, &boundaryHook.State.SqrtPriceX96))
	boundaryHook.tickSqrtPrices = nil // force fallback validation path
	boundaryRes, err := boundaryHook.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut:         true,
		ZeroForOne:      true,
		AmountSpecified: big.NewInt(1_000_000_000_000_000_000),
	})
	require.NoError(t, err)
	require.Negative(t, boundaryRes.DeltaUnspecified.Sign())

	// Native BNB pool (IsNative=true or address(0)) must be rejected by Track even when wrapped address is WBNB.
	nativeStaticPool := f.Pool
	nativeStaticPool.StaticExtra = `{"fee":8388608,"hooks":"0x68964797c2b935d65fd5838f7f8dea309de22888","tS":1,"0x0":[true,false]}`
	_, err = hook.Track(t.Context(), &uniswapv4.HookParam{
		Cfg:         &uniswapv4.Config{ChainID: valueobject.ChainIDBSC},
		RpcClient:   ethrpc.New("http://127.0.0.1:0"),
		Pool:        &nativeStaticPool,
		HookAddress: HookAddress,
		BlockNumber: new(big.Int).SetUint64(f.Pool.BlockNumber),
	})
	require.ErrorIs(t, err, ErrNativeCurrencyNotAllowed)

	zeroAddrPool := f.Pool
	zeroAddrPool.Tokens = []*entity.PoolToken{
		{Address: common.Address{}.Hex(), Symbol: "BNB", Decimals: 18},
		f.Pool.Tokens[1],
	}
	_, err = hook.Track(t.Context(), &uniswapv4.HookParam{
		Cfg:         &uniswapv4.Config{ChainID: valueobject.ChainIDBSC},
		RpcClient:   ethrpc.New("http://127.0.0.1:0"),
		Pool:        &zeroAddrPool,
		HookAddress: HookAddress,
		BlockNumber: new(big.Int).SetUint64(f.Pool.BlockNumber),
	})
	require.ErrorIs(t, err, ErrNativeCurrencyNotAllowed)
}

func TestHookSerialization(t *testing.T) {
	t.Parallel()
	f := readFixtures(t)[0]
	hook := f.hook(t)

	snapshot, err := json.Marshal(&hook.Extra)
	require.NoError(t, err)
	var extra Extra
	require.NoError(t, json.Unmarshal(snapshot, &extra))
	require.Equal(t, hook.Extra, extra)

	require.NoError(t, msgpack.RegisterConcreteType(&Hook{}))
	type cachedHook struct {
		Hook uniswapv4.Hook
	}
	var encoded bytes.Buffer
	encoder := msgpack.NewEncoder(&encoded)
	encoder.IncludeUnexported(true)
	encoder.SetForceAsArray(true)
	require.NoError(t, encoder.Encode(cachedHook{Hook: hook}))
	decoder := msgpack.NewDecoder(&encoded)
	decoder.IncludeUnexported(true)
	decoder.SetForceAsArray(true)
	var decoded cachedHook
	require.NoError(t, decoder.Decode(&decoded))
	require.Equal(t, hook, decoded.Hook)

	// Verify decoded hook still quotes identically.
	resOrig, err := hook.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut:         true,
		ZeroForOne:      true,
		AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.NoError(t, err)
	resDec, err := decoded.Hook.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut:         true,
		ZeroForOne:      true,
		AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.NoError(t, err)
	require.Equal(t, resOrig.DeltaUnspecified, resDec.DeltaUnspecified)
}

func TestLiveBSCQuotes(t *testing.T) {
	url := os.Getenv("PANCAKE_V3_BSC_1BP_RPC")
	if testing.Short() || url == "" {
		t.Skip("set PANCAKE_V3_BSC_1BP_RPC to a BSC archive endpoint")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	client := ethrpc.New(url).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11"))
	defer client.GetETHClient().Close()

	quoteABI := utilabi.MustParseABI([]byte(`[
		{"type":"function","name":"quote","inputs":[{"name":"zeroToOne","type":"bool"},{"name":"amountSpecified","type":"int256"},{"name":"poolId","type":"bytes32"}],"outputs":[{"name":"amountUnspecified","type":"uint256"}],"stateMutability":"nonpayable"}
	]`))
	hookAddr := hexutil.Encode(HookAddress[:])

	callOnchainQuote := func(t *testing.T, block *big.Int, zeroForOne bool, amountSpecified *big.Int, poolID common.Hash) *big.Int {
		t.Helper()
		var out *big.Int
		_, err := client.NewRequest().SetContext(ctx).SetBlockNumber(block).
			AddCall(&ethrpc.Call{
				ABI: quoteABI, Target: hookAddr, Method: "quote",
				Params: []any{zeroForOne, amountSpecified, poolID},
			}, []any{&out}).Call()
		require.NoError(t, err)
		return out
	}

	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			block := new(big.Int).SetUint64(f.Pool.BlockNumber)
			hook := f.hook(t)
			hookExtra, err := hook.Track(ctx, &uniswapv4.HookParam{
				Cfg: &uniswapv4.Config{ChainID: valueobject.ChainIDBSC}, RpcClient: client,
				Pool: &f.Pool, HookAddress: HookAddress, BlockNumber: block,
			})
			require.NoError(t, err)
			require.Equal(t, f.hook(t).Extra, hook.Extra)

			var wrapper uniswapv4.Extra
			require.NoError(t, json.Unmarshal(f.Extra, &wrapper))
			wrapper.HookExtra = hookExtra
			tracked, err := json.Marshal(&wrapper)
			require.NoError(t, err)
			f.Pool.Extra = string(tracked)

			sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDBSC)
			require.NoError(t, err)
			tokens := sim.GetTokens()
			poolID := common.HexToHash(f.Pool.Address)

			for _, q := range f.Quotes {
				res, err := sim.CalcAmountOut(q.params(t, tokens))
				require.NoError(t, err)
				onchain := callOnchainQuote(t, block, q.ZeroForOne, new(big.Int).Neg(mustBig(t, q.Amount)), poolID)
				require.Equal(t, onchain.String(), res.TokenAmountOut.Amount.String(), "exact-in %+v", q)
			}
			for _, q := range f.ExactOutQuotes {
				res, err := sim.CalcAmountIn(q.params(t, tokens))
				require.NoError(t, err)
				onchain := callOnchainQuote(t, block, q.ZeroForOne, mustBig(t, q.AmountOut), poolID)
				require.Equal(t, onchain.String(), res.TokenAmountIn.Amount.String(), "exact-out %+v", q)
			}
		})
	}
}
