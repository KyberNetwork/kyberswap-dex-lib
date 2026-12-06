package unipoolv3

import (
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// TestLive reads each deployed pair as the tracker does and swaps random amounts on it, by eth_call at the block read and
// in the simulator: both must give the same output or the same revert.
func TestLive(t *testing.T) {
	t.Parallel()
	// the storage slots of balanceOf and allowance
	slots := map[string][2]common.Hash{
		"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48": {{31: 9}, {31: 10}},
		"0xdac17f958d2ee523a2206206994597c13d831ec7": {{31: 2}, {31: 5}},
		"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9": {{31: 51}, {31: 52}},
		"0x82af49447d8a07e3bd95bd0d56f35241523fbab1": {{31: 51}, {31: 52}},
		"0xe7e7e741c23a4767831a56a8c99f522c5ac1e7e7": {
			common.HexToHash("0x52c63247e1f47db19d5ce0460030c497f067ca4cebf71ba98eeadabe20bace00"),
			common.HexToHash("0x52c63247e1f47db19d5ce0460030c497f067ca4cebf71ba98eeadabe20bace01")},
	}
	for i, pair := range []struct{ name, env string }{{"USDC-USDT on Ethereum", "ETHEREUM_RPC_URL"},
		{"USDT0-WETH on Arbitrum", "ARBITRUM_RPC_URL"}, {"EV-WETH on Arbitrum", "ARBITRUM_RPC_URL"}} {
		t.Run(pair.name, func(t *testing.T) {
			t.Parallel()
			live := testutil.DialLive(t, testutil.LiveURL(t, pair.env))
			tr, err := NewPoolTracker(testConfig(), live.Ethrpc)
			require.NoError(t, err)
			p, err := tr.GetNewPoolState(t.Context(), createdPools(t)[i], pool.GetNewPoolStateParams{})
			require.NoError(t, err)
			sim, err := NewPoolSimulator(p)
			require.NoError(t, err)
			sim.quoteAt = sim.state.ReadAt.Timestamp

			pair, taker := common.HexToAddress(p.Address), common.HexToAddress("0xbeef")
			funded := map[string]any{}
			for _, token := range sim.Info.Tokens {
				s := slots[token]
				allowed := crypto.Keccak256(common.LeftPadBytes(taker[:], 32), s[1][:])
				funded[token] = map[string]any{"stateDiff": map[common.Hash]common.Hash{
					crypto.Keccak256Hash(common.LeftPadBytes(taker[:], 32), s[0][:]): {4: 1},
					crypto.Keccak256Hash(common.LeftPadBytes(pair[:], 32), allowed):  common.MaxHash,
				}}
			}
			want, calls := make([]string, 200), make([]rpc.BatchElem, 200)
			outs := make([]hexutil.Bytes, len(calls))
			for k := range calls {
				amount := new(big.Int).SetUint64(rand.Uint64() >> rand.IntN(64))
				amount.Lsh(amount.Add(amount, big.NewInt(1)), uint(rand.IntN(40)))
				var kStar uint16
				res, err := sim.CalcAmountOut(amountOutParams(sim, k%2 == 0, amount.String()))
				var reverted *revert.Error
				if err == nil {
					kStar = res.SwapInfo.(*SwapInfo).KStar
					want[k] = res.TokenAmountOut.Amount.String()
				} else if require.ErrorAs(t, err, &reverted); reverted != revert.ErrOutputNotHeld {
					require.Len(t, reverted.Args, len(revertArgs[reverted.Name]), reverted.Name)
					want[k] = "reverted: " + revertData(reverted)
				}
				// swapWithHint((amountIn, amountOut, isToken0Out, to, callBackData), kStar)
				data := hexutil.MustDecode("0x139e881c")
				for _, word := range []common.Hash{{31: 0x40}, common.BigToHash(new(big.Int).SetUint64(uint64(kStar))),
					common.BigToHash(amount), {}, {31: byte((k + 1) % 2)}, common.BytesToHash(taker[:]), {31: 0xa0}, {}} {
					data = append(data, word[:]...)
				}
				calls[k] = rpc.BatchElem{Method: "eth_call", Result: &outs[k], Args: []any{
					map[string]any{"from": taker, "to": pair, "data": hexutil.Bytes(data)}, hexutil.Uint64(p.BlockNumber), funded}}
			}
			for k := 0; k < len(calls); k += 50 {
				require.NoError(t, live.RPC.BatchCallContext(t.Context(), calls[k:k+50]))
			}
			for k, c := range calls {
				got := new(big.Int).SetBytes(outs[k]).String()
				if c.Error != nil {
					var reverted rpc.DataError
					require.True(t, errors.As(c.Error, &reverted), c.Error)
					got = "reverted: " + strings.ToLower(fmt.Sprint(reverted.ErrorData()))
				}
				if want[k] == "" { // the output token refuses, with its own error, to pay what the pair does not hold
					assert.True(t, c.Error != nil && !ownRevert(got), "block %d: %s, got %s", p.BlockNumber, c.Args[0], got)
					continue
				}
				assert.Equal(t, want[k], got, "block %d: %s", p.BlockNumber, c.Args[0])
			}
		})
	}
}

// revertArgs are the types of the arguments of the reverts that carry any.
var revertArgs = map[string][]string{"Panic": {"uint256"}, "UniPoolPairPaused": {"uint64"}}

// revertData is what the pair's revert e returns on chain: the selector of the error's signature, then each argument in
// a word.
func revertData(e *revert.Error) string {
	data := crypto.Keccak256([]byte(e.Name + "(" + strings.Join(revertArgs[e.Name], ",") + ")"))[:4]
	for i := range e.Args {
		word := e.Args[i].Bytes32()
		data = append(data, word[:]...)
	}
	return hexutil.Encode(data)
}

// ownRevert is whether the revert got starts with the selector of an error of the pair, not of a token.
func ownRevert(got string) bool {
	for _, e := range []*revert.Error{revert.ErrUniPoolPairInvalidAmount, revert.ErrUniPoolPairLiquidationParked,
		revert.ErrUniPoolPairLiquidationUnpriceable, revert.ErrUniPoolPairFeeExceedsMax,
		revert.ErrUniPoolPairInsufficientOutput, revert.ErrUniPoolPairInsufficientSwapLiquidity,
		revert.ErrUniPoolPairCollateralReserveOverflow, revert.ErrUniPoolPairFeeCommitUnpriceable,
		revert.ErrUniPoolPairExcessiveSpread, revert.ErrUniPoolPairVirtualPriceDecreased, revert.ErrCryptoSwapConvergence,
		revert.ErrCryptoSwapInvalidInput, revert.ErrCryptoSwapInvalidCoin, revert.ErrTickMathInvalidTick,
		revert.ErrTickMathInvalidPrice, revert.ErrFullMulDivFailed, revert.ErrMulDivFailed, revert.ErrDivFailed,
		revert.ErrExpOverflow, revert.ErrLnWadUndefined, revert.ErrSafeCastOverflow, {Name: "UniPoolPairPaused"}} {
		if strings.HasPrefix(got, "reverted: "+revertData(e)) {
			return true
		}
	}
	return false
}
