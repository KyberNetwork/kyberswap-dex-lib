package refprice

import (
	"context"
	"math"
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	avaxStateView = "0xc3c9e198c735a4b97e3e683f391ccbdd60b69286"
	avaxQuoter    = "0xbe40675BB704506a3C2Ccfb762DcFd1e979845C2"
	tickSpacing   = 60
	multicall3    = "0xcA11bde05977b3631167028862bE2a173976CA11"
)

func word(b []byte) []byte { return common.LeftPadBytes(b, 32) }

func selector(signature string) []byte { return crypto.Keccak256([]byte(signature))[:4] }

// TestLiveQuoteMatchesChain tracks a deployed pool, on a fork or on mainnet, with the v4 tracker and compares the
// simulator with the v4 Quoter at the same block: equal at every sampled size, and measured at sizes
// in between.
// Run: REFPRICE_LIVE_RPC=<url> REFPRICE_LIVE_HOOK=<addr> go test -run TestLiveQuoteMatchesChain -v
func TestLiveQuoteMatchesChain(t *testing.T) {
	url, hookHex := os.Getenv("REFPRICE_LIVE_RPC"), os.Getenv("REFPRICE_LIVE_HOOK")
	if url == "" || hookHex == "" {
		t.Skip("set REFPRICE_LIVE_RPC and REFPRICE_LIVE_HOOK")
	}
	if n, err := strconv.Atoi(os.Getenv("REFPRICE_LIVE_RUNGS")); err == nil {
		rungs = n
	}
	ctx := context.Background()
	hook := common.HexToAddress(hookHex)
	eth, err := ethclient.Dial(url)
	require.NoError(t, err)
	header, err := eth.HeaderByNumber(ctx, nil)
	require.NoError(t, err)
	uniswapv4.RegisterHooksFactory(newHook, hook)
	client := ethrpc.New(url).SetMulticallContract(common.HexToAddress(multicall3))
	first, err := readState(ctx, &uniswapv4.HookParam{RpcClient: client, HookAddress: hook, BlockNumber: header.Number})
	require.NoError(t, err)

	tokens := []common.Address{first.Base, first.Quote}
	slices.SortFunc(tokens, common.Address.Cmp)
	var key []byte
	for _, w := range [][]byte{tokens[0].Bytes(), tokens[1].Bytes(), nil, {tickSpacing}, hook.Bytes()} {
		key = append(key, word(w)...)
	}
	staticExtra, err := json.Marshal(uniswapv4.StaticExtra{TickSpacing: tickSpacing, HooksAddress: hook})
	require.NoError(t, err)
	listed := make([]*entity.PoolToken, 2)
	for i, token := range tokens {
		listed[i] = &entity.PoolToken{Address: hexutil.Encode(token[:]), Swappable: true}
	}
	tracker := uniswapv4.NewPoolTracker(&uniswapv4.Config{
		ChainID: valueobject.ChainIDAvalancheCChain, DexID: uniswapv4.DexType,
		StateViewAddress: avaxStateView, Multicall3Address: multicall3, FetchTickFromStateView: true,
	}, client, nil)
	p, err := tracker.GetNewPoolState(ctx, entity.Pool{
		Address: hexutil.Encode(crypto.Keccak256(key)), Exchange: uniswapv4.DexType, Type: uniswapv4.DexType,
		StaticExtra: string(staticExtra), Reserves: entity.PoolReserves{"0", "0"}, Tokens: listed,
	}, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.Equal(t, string(valueobject.ExchangeUniswapV4RefPrice), p.Exchange)
	p.Timestamp = int64(header.Time)
	sim, err := uniswapv4.NewPoolSimulator(p, valueobject.ChainIDAvalancheCChain)
	require.NoError(t, err)

	var extra uniswapv4.Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	var tracked Hook
	require.NoError(t, json.Unmarshal(extra.HookExtra, &tracked))
	rpcClient, err := rpc.Dial(url)
	require.NoError(t, err)

	for _, buy := range []bool{true, false} {
		side := tracked.State.Sell
		in, out := first.Base, first.Quote
		if buy {
			side, in, out = tracked.State.Buy, first.Quote, first.Base
		}
		sampled := map[string]bool{}
		var sizes []*big.Int
		for i, point := range side.Points {
			sampled[point.In.Dec()] = true
			sizes = append(sizes, point.In.ToBig())
			if i == 0 {
				sizes = append(sizes, new(big.Int).Div(point.In.ToBig(), big.NewInt(2)))
				continue
			}
			// sizes strictly between two rungs
			lo, hi := side.Points[i-1].In.Float64(), point.In.Float64()
			for _, f := range []float64{0.07, 0.31, 0.5, 0.77, 0.96} {
				size, _ := big.NewFloat(lo * math.Pow(hi/lo, f)).Int(nil)
				sizes = append(sizes, size)
			}
		}
		batch := make([]rpc.BatchElem, len(sizes))
		results := make([]hexutil.Bytes, len(sizes))
		zeroForOne := []byte{0}
		if in == tokens[0] {
			zeroForOne = []byte{1}
		}
		for i, size := range sizes {
			// quoteExactInputSingle(((c0,c1,fee,tickSpacing,hooks),zeroForOne,exactAmount,hookData))
			data := selector("quoteExactInputSingle(((address,address,uint24,int24,address),bool,uint128,bytes))")
			data = append(data, word([]byte{32})...)
			data = append(data, key...)
			for _, w := range [][]byte{zeroForOne, size.Bytes(), big.NewInt(256).Bytes(), nil} {
				data = append(data, word(w)...)
			}
			batch[i] = rpc.BatchElem{Method: "eth_call", Result: &results[i], Args: []any{
				map[string]any{"to": avaxQuoter, "data": hexutil.Bytes(data)}, hexutil.EncodeUint64(p.BlockNumber)}}
		}
		for start := 0; start < len(batch); start += 50 {
			require.NoError(t, rpcClient.BatchCallContext(ctx, batch[start:min(start+50, len(batch))]))
		}

		var exact, between, over, under, bothRefuse, lost, falseFill int
		var errs []float64
		var gas []int64
		for i, size := range sizes {
			if batch[i].Error != nil {
				require.True(t, strings.Contains(batch[i].Error.Error(), "revert"), "rpc: %v", batch[i].Error)
			}
			res, simErr := sim.CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: hexutil.Encode(in[:]), Amount: new(big.Int).Set(size)},
				TokenOut:      hexutil.Encode(out[:])})
			chainFills := batch[i].Error == nil && new(big.Int).SetBytes(results[i][:32]).Sign() > 0
			isSample := sampled[uint256.MustFromBig(size).Dec()]
			if chainFills {
				gas = append(gas, new(big.Int).SetBytes(results[i][32:64]).Int64())
			}
			switch {
			case !chainFills && simErr != nil:
				bothRefuse++
			case !chainFills:
				require.False(t, isSample, "buy=%v sample %s: chain refuses, simulator fills", buy, size)
				falseFill++
			case simErr != nil:
				require.False(t, isSample, "buy=%v sample %s: chain fills, simulator: %v", buy, size, simErr)
				lost++
			default:
				want := new(big.Int).SetBytes(results[i][:32])
				inverse, err := sim.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: *res.TokenAmountOut,
					TokenIn: hexutil.Encode(in[:])})
				require.NoError(t, err)
				require.LessOrEqual(t, inverse.TokenAmountIn.Amount.Cmp(size), 0, "buy=%v inverse of %s", buy, size)
				if isSample {
					require.Equal(t, want.String(), res.TokenAmountOut.Amount.String(), "buy=%v sample %s", buy, size)
					exact++
					continue
				}
				between++
				chain, _ := want.Float64()
				got, _ := res.TokenAmountOut.Amount.Float64()
				ppm := (got/chain - 1) * 1e6
				if math.Abs(got-chain) <= 1 { // rounding
					ppm = 0
				}
				errs = append(errs, ppm)
				if ppm > 0.5 {
					over++
				} else if ppm < -0.5 {
					under++
				}
			}
		}
		slices.Sort(errs)
		slices.Sort(gas)
		if len(gas) > 0 {
			t.Logf("GAS source=%s quoterMedian=%d", tracked.State.Source, gas[len(gas)/2])
		}
		var lowest, median, highest float64
		if len(errs) > 0 {
			lowest, median, highest = errs[0], errs[len(errs)/2], errs[len(errs)-1]
		}
		t.Logf("RESULT buy=%v rungs=%d exact=%d between=%d over=%d under=%d minPpm=%.1f medPpm=%.2f maxPpm=%.1f "+
			"bothRefuse=%d lost=%d falseFill=%d", buy, rungs, exact, between, over, under, lowest, median, highest,
			bothRefuse, lost, falseFill)
	}
}
