package aquaspace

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
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type quoteCase struct {
	ZeroForOne bool
	Amount     string
	Output     string
}

type fixture struct {
	Pool               entity.Pool
	StaticExtra, Extra json.RawMessage
	Quotes             []quoteCase
	ProtocolFeeQuotes  []quoteCase
}

func readFixture(t *testing.T) fixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/avalanche.json")
	require.NoError(t, err)
	var f fixture
	require.NoError(t, json.Unmarshal(raw, &f))
	f.Pool.StaticExtra, f.Pool.Extra = string(f.StaticExtra), string(f.Extra)
	return f
}

func (f fixture) hook(t *testing.T) *Hook {
	t.Helper()
	var wrapper uniswapv4.Extra
	require.NoError(t, json.Unmarshal(f.Extra, &wrapper))
	hook, ok := uniswapv4.GetHook(HookAddress, &uniswapv4.HookParam{
		Cfg:       &uniswapv4.Config{ChainID: valueobject.ChainIDAvalancheCChain},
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

func TestAvalancheQuotes(t *testing.T) {
	t.Parallel()
	f := readFixture(t)
	sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDAvalancheCChain)
	require.NoError(t, err)
	require.Equal(t, valueobject.ExchangeUniswapV4AquaSpace, sim.GetExchange())
	tokens := sim.GetTokens()
	for _, q := range f.Quotes {
		params := q.params(t, tokens)
		result, err := sim.CalcAmountOut(params)
		require.NoError(t, err, "%+v", q)
		require.Equal(t, q.Output, result.TokenAmountOut.Amount.String(), "%+v", q)
		require.Zero(t, result.RemainingTokenAmountIn.Amount.Sign())
		require.GreaterOrEqual(t, result.Gas, int64(baseGas))
		if params.TokenAmountIn.Amount.Int64() >= 14_000_000_000 {
			require.Greater(t, result.Gas, int64(baseGas))
		}
	}
	meta := sim.GetMetaInfo(tokens[0], tokens[1]).(uniswapv4.PoolMetaInfo)
	require.Equal(t, f.Pool.BlockNumber, meta.BlockNumber)
	require.Equal(t, HookAddress, meta.HookAddress)
	require.Empty(t, meta.HookData)
}

func TestUpdateBalanceAndClone(t *testing.T) {
	t.Parallel()
	f := readFixture(t)
	original, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDAvalancheCChain)
	require.NoError(t, err)
	sim := original.CloneState()
	params := f.Quotes[2].params(t, sim.GetTokens())

	first, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	repeated, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	require.Equal(t, first, repeated)

	effects := first.SwapInfo.(uniswapv4.SwapInfo).HookSwapInfo.(swapState)
	require.NotEqual(t, f.hook(t).State.Price, effects.Price)
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  params.TokenAmountIn,
		TokenAmountOut: *first.TokenAmountOut,
		SwapInfo:       first.SwapInfo,
	})
	require.Equal(t, effects.Reserves[0].ToBig(), sim.GetReserves()[0])
	require.Equal(t, effects.Reserves[1].ToBig(), sim.GetReserves()[1])
	// The pool pays the author fee as part of its gross output.
	require.Negative(t, first.TokenAmountOut.Amount.Cmp(new(big.Int).Sub(original.GetReserves()[1], sim.GetReserves()[1])))
	second, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	require.Negative(t, second.TokenAmountOut.Amount.Cmp(first.TokenAmountOut.Amount))
	unchanged, err := original.CalcAmountOut(params)
	require.NoError(t, err)
	require.Equal(t, first, unchanged)
}

func TestUnsupportedAndUnavailableSwaps(t *testing.T) {
	t.Parallel()
	f := readFixture(t)
	sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDAvalancheCChain)
	require.NoError(t, err)
	tokens := sim.GetTokens()
	_, err = sim.CalcAmountIn(pool.CalcAmountInParams{
		TokenIn:        tokens[0],
		TokenAmountOut: pool.TokenAmount{Token: tokens[1], Amount: big.NewInt(1_000_000)},
	})
	require.ErrorIs(t, err, ErrExactOutput)

	hook := f.hook(t)
	params := &uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(100_000_000)}
	insufficient := hook.CloneState().(*Hook)
	insufficient.State.Reserves[1].SetUint64(1)
	_, err = insufficient.BeforeSwap(params)
	require.ErrorIs(t, err, ErrInsufficientDepth)

	unreconciled := hook.CloneState().(*Hook)
	unreconciled.State.Balances[0].AddUint64(&unreconciled.State.Balances[0], 1)
	_, err = unreconciled.BeforeSwap(params)
	require.ErrorIs(t, err, ErrUnreconciled)

	exhausted := hook.CloneState().(*Hook)
	exhausted.State.Liquidity.Clear()
	exhausted.State.Nearest = -887272
	_, err = exhausted.BeforeSwap(params)
	require.ErrorIs(t, err, ErrInsufficientDepth)

	for _, invalid := range []*big.Int{nil, big.NewInt(0), big.NewInt(-1), new(big.Int).Lsh(big.NewInt(1), 127)} {
		params.AmountSpecified = invalid
		_, err = hook.BeforeSwap(params)
		require.ErrorIs(t, err, ErrInvalidAmount)
	}
}

func TestLiveAvalancheQuotes(t *testing.T) {
	url := os.Getenv("AQUASPACE_AVALANCHE_RPC")
	if testing.Short() || url == "" {
		t.Skip("set AQUASPACE_AVALANCHE_RPC to an Avalanche archive endpoint")
	}
	f := readFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	client := ethrpc.New(url).SetMulticallContract(common.HexToAddress("0xca11bde05977b3631167028862be2a173976ca11"))
	defer client.GetETHClient().Close()
	block := new(big.Int).SetUint64(f.Pool.BlockNumber)
	hook := f.hook(t)
	hookExtra, err := hook.Track(ctx, &uniswapv4.HookParam{
		Cfg: &uniswapv4.Config{ChainID: valueobject.ChainIDAvalancheCChain}, RpcClient: client,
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
	sim, err := uniswapv4.NewPoolSimulator(f.Pool, valueobject.ChainIDAvalancheCChain)
	require.NoError(t, err)
	hookAddr := hexutil.Encode(HookAddress[:])
	poolID := common.HexToHash(f.Pool.Address)
	for _, q := range f.Quotes {
		var onchain *big.Int
		_, err := client.NewRequest().SetContext(ctx).SetBlockNumber(block).
			AddCall(&ethrpc.Call{
				ABI: hookABI, Target: hookAddr, Method: "quote",
				Params: []any{q.ZeroForOne, new(big.Int).Neg(amount(t, q.Amount)), poolID},
			}, []any{&onchain}).Call()
		require.NoError(t, err)
		require.Equal(t, q.Output, onchain.String())
		result, err := sim.CalcAmountOut(q.params(t, sim.GetTokens()))
		require.NoError(t, err)
		require.Equal(t, onchain, result.TokenAmountOut.Amount)
	}
}

func TestProtocolFeeRounding(t *testing.T) {
	t.Parallel()
	f := readFixture(t)
	hook := f.hook(t)
	hook.ProtocolFee = [2]uint32{2500, 6000}
	for _, q := range f.ProtocolFeeQuotes {
		in := uint256.MustFromDecimal(q.Amount)
		out, _, _, err := hook.quote(q.ZeroForOne, *in)
		require.NoError(t, err)
		require.Equal(t, q.Output, out.Dec(), "%+v", q)
	}
}

func TestHookSerialization(t *testing.T) {
	t.Parallel()
	f := readFixture(t)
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
