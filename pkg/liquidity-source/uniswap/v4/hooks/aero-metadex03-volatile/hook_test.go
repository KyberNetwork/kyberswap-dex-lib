package aerometadex03volatile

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
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type quoteCase struct {
	ZeroForOne bool
	Amount     string
	Output     string
}

type fixture struct {
	Name               string
	Pool               entity.Pool
	StaticExtra, Extra json.RawMessage
	Quotes             []quoteCase
}

func readFixtures(t *testing.T) []fixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/base.json")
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
		Cfg:       &uniswapv4.Config{ChainID: valueobject.ChainIDBase},
		HookExtra: uniswapv4.HookExtra(wrapper.HookExtra),
	})
	require.True(t, ok)
	return hook.(*Hook)
}

func amount(t *testing.T, s string) *big.Int {
	t.Helper()
	n, ok := new(big.Int).SetString(s, 10)
	require.True(t, ok)
	return n
}

func (q quoteCase) params(t *testing.T, tokens []string) pool.CalcAmountOutParams {
	t.Helper()
	in, out := 0, 1
	if !q.ZeroForOne {
		in, out = 1, 0
	}
	return pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokens[in], Amount: amount(t, q.Amount)},
		TokenOut:      tokens[out],
	}
}

func TestBaseQuotes(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDBase)
			require.NoError(t, err)
			require.Equal(t, valueobject.ExchangeUniswapV4AeroMetaDEX03, sim.GetExchange())

			tokens := sim.GetTokens()
			for _, q := range f.Quotes {
				params := q.params(t, tokens)
				result, err := sim.CalcAmountOut(params)
				require.NoError(t, err, "%+v", q)
				require.Equal(t, q.Output, result.TokenAmountOut.Amount.String(), "%+v", q)
				require.Zero(t, result.RemainingTokenAmountIn.Amount.Sign())
				require.GreaterOrEqual(t, result.Gas, int64(baseGas))
			}

			meta := sim.GetMetaInfo(tokens[0], tokens[1]).(uniswapv4.PoolMetaInfo)
			require.Equal(t, f.Pool.BlockNumber, meta.BlockNumber)
			require.Equal(t, HookAddress, meta.HookAddress)
			require.Empty(t, meta.HookData)
		})
	}
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDBase)
			require.NoError(t, err)
			testutil.TestCalcAmountIn(t, sim)
		})
	}
}

func TestUpdateBalanceAndClone(t *testing.T) {
	t.Parallel()
	f := readFixtures(t)[0]
	original, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDBase)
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
	require.Equal(t, effects.Reserves[0].ToBig(), sim.GetReserves()[0])
	require.Equal(t, effects.Reserves[1].ToBig(), sim.GetReserves()[1])
	// Backing pool pays gross output (net output + 1 bp author fee),
	// and transfers pool fee out to PoolFees so reserve0 grows by less than amountIn.
	require.Negative(t, first.TokenAmountOut.Amount.Cmp(new(big.Int).Sub(original.GetReserves()[1], sim.GetReserves()[1])))
	require.Negative(t, new(big.Int).Sub(sim.GetReserves()[0], original.GetReserves()[0]).Cmp(params.TokenAmountIn.Amount))

	second, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	require.Negative(t, second.TokenAmountOut.Amount.Cmp(first.TokenAmountOut.Amount))

	unchanged, err := original.CalcAmountOut(params)
	require.NoError(t, err)
	require.Equal(t, first, unchanged)
}

func TestProtocolFeeRoundingAndInverse(t *testing.T) {
	t.Parallel()
	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			hook := f.hook(t)
			hook.ProtocolFee = [2]uint32{2500, 6000}

			for _, q := range f.Quotes {
				in := uint256.MustFromDecimal(q.Amount)
				out, _, err := hook.quoteExactIn(q.ZeroForOne, *in)
				require.NoError(t, err)

				// Exact-out inverse must return minimal amountIn with quoteExactIn(amountIn) >= out.
				gotIn, _, err := hook.quoteExactOut(q.ZeroForOne, out)
				require.NoError(t, err)
				checkOut, _, err := hook.quoteExactIn(q.ZeroForOne, gotIn)
				require.NoError(t, err)
				require.False(t, checkOut.Lt(&out))

				if gotIn.CmpUint64(1) > 0 {
					var prevIn uint256.Int
					prevIn.SubUint64(&gotIn, 1)
					prevOut, _, prevErr := hook.quoteExactIn(q.ZeroForOne, prevIn)
					if prevErr == nil {
						require.True(t, prevOut.Lt(&out))
					}
				}
			}
		})
	}
}

func TestInvalidInputsAndState(t *testing.T) {
	t.Parallel()
	f := readFixtures(t)[0]
	hook := f.hook(t)

	for _, invalid := range []*big.Int{nil, big.NewInt(0), big.NewInt(-1), new(big.Int).Lsh(big.NewInt(1), 127)} {
		_, err := hook.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: invalid})
		require.ErrorIs(t, err, ErrInvalidAmount)
		_, err = hook.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: false, ZeroForOne: true, AmountSpecified: invalid})
		require.ErrorIs(t, err, ErrInvalidAmount)
	}

	// Exceeding reserve on exact-out must fail with ErrInsufficientLiquidity.
	_, err := hook.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut:         false,
		ZeroForOne:      true,
		AmountSpecified: hook.State.Reserves[1].ToBig(),
	})
	require.ErrorIs(t, err, ErrInsufficientLiquidity)

	// Missing pool config must fail with ErrInvalidState.
	empty := &Hook{}
	_, err = empty.BeforeSwap(&uniswapv4.BeforeSwapParams{
		CalcOut:         true,
		ZeroForOne:      true,
		AmountSpecified: big.NewInt(1_000_000),
	})
	require.ErrorIs(t, err, ErrInvalidState)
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
}

func TestLiveBaseQuotes(t *testing.T) {
	url := os.Getenv("AERO_METADEX03_BASE_RPC")
	if testing.Short() || url == "" {
		t.Skip("set AERO_METADEX03_BASE_RPC to a Base archive endpoint")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	client := ethrpc.New(url).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11"))
	defer client.GetETHClient().Close()

	hookAddr := hexutil.Encode(HookAddress[:])

	for _, f := range readFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			block := new(big.Int).SetUint64(f.Pool.BlockNumber)
			hook := f.hook(t)
			hookExtra, err := hook.Track(ctx, &uniswapv4.HookParam{
				Cfg: &uniswapv4.Config{ChainID: valueobject.ChainIDBase}, RpcClient: client,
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

			sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDBase)
			require.NoError(t, err)
			tokens := sim.GetTokens()
			poolID := common.HexToHash(f.Pool.Address)

			for _, q := range f.Quotes {
				// Exact-in on-chain parity (0-wei match).
				var onchainOut *big.Int
				_, err := client.NewRequest().SetContext(ctx).SetBlockNumber(block).
					AddCall(&ethrpc.Call{
						ABI: hookABI, Target: hookAddr, Method: "quote",
						Params: []any{q.ZeroForOne, new(big.Int).Neg(amount(t, q.Amount)), poolID},
					}, []any{&onchainOut}).Call()
				require.NoError(t, err)
				require.Equal(t, q.Output, onchainOut.String())

				outRes, err := sim.CalcAmountOut(q.params(t, tokens))
				require.NoError(t, err)
				require.Equal(t, onchainOut, outRes.TokenAmountOut.Amount)

				// Exact-out on-chain parity (0-wei match).
				var onchainIn *big.Int
				_, err = client.NewRequest().SetContext(ctx).SetBlockNumber(block).
					AddCall(&ethrpc.Call{
						ABI: hookABI, Target: hookAddr, Method: "quote",
						Params: []any{q.ZeroForOne, amount(t, q.Output), poolID},
					}, []any{&onchainIn}).Call()
				require.NoError(t, err)

				inIdx, outIdx := 0, 1
				if !q.ZeroForOne {
					inIdx, outIdx = 1, 0
				}
				inRes, err := sim.CalcAmountIn(pool.CalcAmountInParams{
					TokenAmountOut: pool.TokenAmount{Token: tokens[outIdx], Amount: amount(t, q.Output)},
					TokenIn:        tokens[inIdx],
				})
				require.NoError(t, err)
				require.Equal(t, onchainIn, inRes.TokenAmountIn.Amount)
			}
		})
	}
}
