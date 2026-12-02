package woofiop

import (
	"bytes"
	"context"
	"math"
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
}

type fixture struct {
	Name        string
	Pool        entity.Pool
	StaticExtra json.RawMessage
	Extra       json.RawMessage
	Quotes      []quoteCase
}

func readFixtures(t *testing.T) []fixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/optimism.json")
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
		Cfg:       &uniswapv4.Config{ChainID: valueobject.ChainIDOptimism},
		HookExtra: uniswapv4.HookExtra(wrapper.HookExtra),
		QuoteAt:   f.Pool.Timestamp,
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

func TestOptimismQuotes(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDOptimism)
			require.NoError(t, err)
			require.Equal(t, valueobject.ExchangeUniswapV4WooFiOp, sim.GetExchange())

			tokens := sim.GetTokens()
			for _, q := range f.Quotes {
				params := q.params(t, tokens)
				result, err := sim.CalcAmountOut(params)
				require.NoError(t, err, "%+v", q)
				require.Equal(t, q.Output, result.TokenAmountOut.Amount.String(), "%+v", q)
				require.Zero(t, result.RemainingTokenAmountIn.Amount.Sign())
				require.GreaterOrEqual(t, result.Gas, int64(baseGasQuoteBase))
			}

			meta := sim.GetMetaInfo(tokens[0], tokens[1]).(uniswapv4.PoolMetaInfo)
			require.Equal(t, f.Pool.BlockNumber, meta.BlockNumber)
			require.Equal(t, HookAddress, meta.HookAddress)
			require.Empty(t, meta.HookData)
		})
	}
}

func TestCalcAmountIn(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDOptimism)
			require.NoError(t, err)
			testutil.TestCalcAmountIn(t, sim, 16)
		})
	}
}

func TestUpdateBalanceAndClone(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			original, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDOptimism)
			require.NoError(t, err)

			sim := original.CloneState()
			params := f.Quotes[1].params(t, sim.GetTokens())

			first, err := sim.CalcAmountOut(params)
			require.NoError(t, err)
			repeated, err := sim.CalcAmountOut(params)
			require.NoError(t, err)
			require.Equal(t, first, repeated)

			effects := first.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo.(swapState)

			sim.UpdateBalance(pool.UpdateBalanceParams{
				TokenAmountIn:  params.TokenAmountIn,
				TokenAmountOut: *first.TokenAmountOut,
				SwapInfo:       first.SwapInfo,
			})
			require.Equal(t, effects.Tokens[0].Reserve.ToBig(), sim.GetReserves()[0])
			require.Equal(t, effects.Tokens[1].Reserve.ToBig(), sim.GetReserves()[1])

			second, err := sim.CalcAmountOut(params)
			require.NoError(t, err)
			require.Negative(t, second.TokenAmountOut.Amount.Cmp(first.TokenAmountOut.Amount))

			// Original must remain untouched after clone mutation.
			unchanged, err := original.CalcAmountOut(params)
			require.NoError(t, err)
			require.Equal(t, first, unchanged)

			// Verify UpdateBalance also works cleanly for CalcAmountIn on an independent clone.
			simIn := original.CloneState()
			inParams := pool.CalcAmountInParams{
				TokenAmountOut: *first.TokenAmountOut,
				TokenIn:        params.TokenAmountIn.Token,
			}
			resIn, err := simIn.(pool.IPoolExactOutSimulator).CalcAmountIn(inParams)
			require.NoError(t, err)
			require.LessOrEqual(t, resIn.TokenAmountIn.Amount.Cmp(params.TokenAmountIn.Amount), 0)
			effectsIn := resIn.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo.(swapState)
			simIn.UpdateBalance(pool.UpdateBalanceParams{
				TokenAmountIn:  *resIn.TokenAmountIn,
				TokenAmountOut: inParams.TokenAmountOut,
				SwapInfo:       resIn.SwapInfo,
			})
			require.Equal(t, effectsIn.Tokens[0].Reserve.ToBig(), simIn.GetReserves()[0])
			require.Equal(t, effectsIn.Tokens[1].Reserve.ToBig(), simIn.GetReserves()[1])

			// Original still untouched.
			unchangedAfterIn, err := original.CalcAmountOut(params)
			require.NoError(t, err)
			require.Equal(t, first, unchangedAfterIn)
		})
	}
}

func TestProtocolFeeQuotes(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			baseHook := f.hook(t)
			pfHook := baseHook.CloneState().(*Hook)
			pfHook.ProtocolFee = [2]uint32{2500, 6000}

			for _, q := range f.Quotes {
				in := uint256.MustFromDecimal(q.Amount)
				noPF, _, err := baseHook.quoteExactIn(q.ZeroForOne, *in)
				require.NoError(t, err)

				withPF, _, err := pfHook.quoteExactIn(q.ZeroForOne, *in)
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
		})
	}
}

func TestInvalidInputsAndStateGuards(t *testing.T) {
	t.Parallel()
	fixtures := readFixtures(t)
	f := fixtures[0]
	hook := f.hook(t)
	baseIdx := 0
	if hook.QuoteIdx == 0 {
		baseIdx = 1
	}

	// Nil params must fail safely without panic.
	_, err := hook.BeforeSwap(nil)
	require.ErrorIs(t, err, ErrInvalidAmount)
	require.Zero(t, hook.NextTrackAt(nil))
	_, err = hook.Track(t.Context(), nil)
	require.ErrorIs(t, err, ErrInvalidState)

	// Native ETH pool (IsNative=true or address(0)) must be rejected by Track even when wrapped address is WETH.
	nativePool := f.Pool
	nativePool.StaticExtra = `{"0x0":[true,false],"fee":8388608,"tS":1,"hooks":"0x41ef917128875f75da696a31654440d05d322888"}`
	_, err = hook.Track(t.Context(), &uniswapv4.HookParam{
		Cfg:         &uniswapv4.Config{ChainID: valueobject.ChainIDOptimism},
		RpcClient:   ethrpc.New("http://127.0.0.1:0"),
		BlockNumber: big.NewInt(1),
		Pool:        &nativePool,
		HookAddress: HookAddress,
	})
	require.ErrorIs(t, err, ErrNativeCurrencyNotAllowed)

	zeroAddrPool := f.Pool
	zeroAddrPool.StaticExtra = `{"0x0":[false,false],"fee":8388608,"tS":1,"hooks":"0x41ef917128875f75da696a31654440d05d322888"}`
	zeroAddrPool.Tokens = []*entity.PoolToken{
		{Address: common.Address{}.Hex(), Decimals: 18, Swappable: true},
		f.Pool.Tokens[1],
	}
	_, err = hook.Track(t.Context(), &uniswapv4.HookParam{
		Cfg:         &uniswapv4.Config{ChainID: valueobject.ChainIDOptimism},
		RpcClient:   ethrpc.New("http://127.0.0.1:0"),
		BlockNumber: big.NewInt(1),
		Pool:        &zeroAddrPool,
		HookAddress: HookAddress,
	})
	require.ErrorIs(t, err, ErrNativeCurrencyNotAllowed)

	// Unknown token rejected cleanly by simulator.
	sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDOptimism)
	require.NoError(t, err)
	_, err = sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0x000000000000000000000000000000000000dead", Amount: big.NewInt(1_000_000)},
		TokenOut:      sim.GetTokens()[1],
	})
	require.Error(t, err)

	for _, invalid := range []*big.Int{nil, big.NewInt(0), big.NewInt(-1), new(big.Int).Lsh(big.NewInt(1), 127)} {
		_, err := hook.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: invalid})
		require.ErrorIs(t, err, ErrInvalidAmount)
		_, err = hook.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: false, ZeroForOne: true, AmountSpecified: invalid})
		require.ErrorIs(t, err, ErrInvalidAmount)
	}

	// Missing pool config must fail with ErrInvalidState.
	empty := &Hook{}
	_, err = empty.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(1_000_000),
	})
	require.ErrorIs(t, err, ErrInvalidState)

	// Paused WooPPV2 fails closed and reports zero reserves.
	paused := hook.CloneState().(*Hook)
	paused.Paused = true
	_, err = paused.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrPoolPaused)
	res, err := paused.GetReserves(t.Context(), nil)
	require.NoError(t, err)
	require.Equal(t, entity.PoolReserves{"0", "0"}, res)

	// Paused Wooracle fails closed and reports zero reserves.
	oraclePaused := hook.CloneState().(*Hook)
	oraclePaused.OraclePaused = true
	_, err = oraclePaused.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrOraclePaused)
	res, err = oraclePaused.GetReserves(t.Context(), nil)
	require.NoError(t, err)
	require.Equal(t, entity.PoolReserves{"0", "0"}, res)

	// Stale Wooracle timestamp (past timestamp + staleDuration) fails closed when CloPreferred is false.
	stale := hook.CloneState().(*Hook)
	stale.QuoteAt = stale.Timestamp + stale.StaleDuration + 1
	stale.State.Oracle[baseIdx].CloPreferred = false
	_, err = stale.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrOracleNotFeasible)

	// Negative timestamp fails closed without int64 underflow/overflow.
	negTs := hook.CloneState().(*Hook)
	negTs.Timestamp = math.MinInt64
	negTs.State.Oracle[baseIdx].CloPreferred = false
	_, err = negTs.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrOracleNotFeasible)

	// Out-of-bound Wooracle price relative to Chainlink fails closed.
	outOfBound := hook.CloneState().(*Hook)
	outOfBound.State.Oracle[baseIdx].Price.Mul(&outOfBound.State.Oracle[baseIdx].Price, uint256.NewInt(2))
	_, err = outOfBound.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrOracleNotFeasible)

	// Input live balance below tracked reserve fails closed (WooPPV2Aggregator._checkCapBal).
	inShort := hook.CloneState().(*Hook)
	inShort.State.Tokens[0].Balance.Clear()
	_, err = inShort.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrInsufficientInputReserve)

	// CapBal exceeded fails closed.
	capHit := hook.CloneState().(*Hook)
	capHit.State.Tokens[0].CapBal = capHit.State.Tokens[0].Reserve
	_, err = capHit.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(1),
	})
	require.ErrorIs(t, err, ErrCapBalanceExceeded)

	// Insufficient output reserve fails closed.
	noOut := hook.CloneState().(*Hook)
	noOut.State.Tokens[1].Balance.Clear()
	_, err = noOut.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrInsufficientReserve)

	// Out-of-bounds FeePips fails with ErrInvalidState.
	badFeePips := hook.CloneState().(*Hook)
	badFeePips.FeePips = maxAuthorFeePips + 1
	_, err = badFeePips.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrInvalidState)

	// Spread + gamma >= 1e18 fails safely with ErrArithmeticOverflow (no uint256 underflow).
	badSpread := hook.CloneState().(*Hook)
	badSpread.State.Oracle[baseIdx].Spread = 2_000_000_000_000_000_000
	_, err = badSpread.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrArithmeticOverflow)

	// MaxNotionalSwap exceeded fails closed.
	lowNotional := hook.CloneState().(*Hook)
	lowNotional.State.Tokens[baseIdx].MaxNotionalSwap.SetUint64(1)
	_, err = lowNotional.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrNotionalExceedsLimit)

	// MaxGamma exceeded fails closed.
	lowGamma := hook.CloneState().(*Hook)
	lowGamma.State.Tokens[baseIdx].MaxGamma.Clear()
	_, err = lowGamma.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.ErrorIs(t, err, ErrGammaExceedsLimit)

	// CloPreferred fallback succeeds when Wooracle is stale.
	cloFallback := hook.CloneState().(*Hook)
	cloFallback.QuoteAt = cloFallback.Timestamp + cloFallback.StaleDuration + 10
	cloFallback.State.Oracle[baseIdx].CloPreferred = true
	resClo, err := cloFallback.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.NoError(t, err)
	require.Negative(t, resClo.DeltaUnspecified.Sign())

	// Timestamp near MaxInt64 does not wrap int64 stale check.
	maxTs := hook.CloneState().(*Hook)
	maxTs.Timestamp = math.MaxInt64
	maxTs.StaleDuration = 120
	_, err = maxTs.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut: true, ZeroForOne: true, AmountSpecified: mustBig(t, f.Quotes[0].Amount),
	})
	require.NoError(t, err)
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

func TestLiveOptimismQuotes(t *testing.T) {
	url := os.Getenv("WOOFI_OP_RPC")
	if testing.Short() || url == "" {
		t.Skip("set WOOFI_OP_RPC to an Optimism RPC endpoint")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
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
				Cfg: &uniswapv4.Config{ChainID: valueobject.ChainIDOptimism}, RpcClient: client,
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

			sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDOptimism)
			require.NoError(t, err)
			tokens := sim.GetTokens()
			poolID := common.HexToHash(f.Pool.Address)

			for _, q := range f.Quotes {
				res, err := sim.CalcAmountOut(q.params(t, tokens))
				require.NoError(t, err)
				onchain := callOnchainQuote(t, block, q.ZeroForOne, new(big.Int).Neg(mustBig(t, q.Amount)), poolID)
				require.Equal(t, onchain.String(), res.TokenAmountOut.Amount.String(), "exact-in %+v", q)
			}
		})
	}
}
