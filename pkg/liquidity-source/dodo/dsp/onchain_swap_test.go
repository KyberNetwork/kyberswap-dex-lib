package dsp

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// onchainState is a pool's getPMMStateForCall: B0 and Q0 are the adjusted targets, as the tracker stores them.
type onchainState struct {
	I, K, B, Q, B0, Q0 string
	R                  int
}

type onchainSwap struct {
	name                       string // tx hash
	pool, lpFeeRate, mtFeeRate string
	sellBase                   bool
	amountIn, amountOut        string
	pre, post                  onchainState
}

// onchainSwaps are DSP swaps on Arbitrum (0x3978…/USDC.e). pre and post are the pool state right before and right
// after the swap, read at its index in its block; the fee rates are getUserFeeRate of the tx origin, the ones its
// swap paid. The pool's balances equal its reserves before each swap. A DPP/DSP stores R, and the target of the token sold when R changes; the tracker stores
// the adjusted targets, so the replay compares those.
var onchainSwaps = []onchainSwap{
	{
		// sellBase staying ABOVE_ONE, mt fee 2%: block 529727424, tx index 22
		name: "0x7c49f429c00427efca32a552ca42d8f2313a538eb2c5f254f44c55b408287cab",
		pool: "0xabe47b36913935479557528440a7e9f0435f555f", lpFeeRate: "80000000000000000", mtFeeRate: "20000000000000000",
		sellBase: true, amountIn: "235985", amountOut: "129889153",
		pre:  onchainState{I: "611550000000000000000", K: "100000000000000", B: "5466055", Q: "832797316", B0: "6420170", Q0: "249297943", R: 1},
		post: onchainState{I: "611550000000000000000", K: "100000000000000", B: "5702040", Q: "700021738", B0: "6439049", Q0: "249297943", R: 1},
	},
	{
		// sellBase crossing R ABOVE_ONE -> BELOW_ONE, mt fee 2%: block 529727436, tx index 10
		name: "0x8715f267df7ac0ea047851e314520555adaa7109618265d4414f0580257fee6f",
		pool: "0xabe47b36913935479557528440a7e9f0435f555f", lpFeeRate: "80000000000000000", mtFeeRate: "20000000000000000",
		sellBase: true, amountIn: "956296", amountOut: "526331841",
		pre:  onchainState{I: "611550000000000000000", K: "100000000000000", B: "5702040", Q: "700021738", B0: "6439049", Q0: "249297943", R: 1},
		post: onchainState{I: "611550000000000000000", K: "100000000000000", B: "6658336", Q: "161993634", B0: "6439049", Q0: "296087498", R: 2},
	},
}

var onchainTokens = []string{"0x397846a8078d4845c7f5c6ca76aebbcfdc044fae", "0xff970a61a04b1ca14834a43f5de4533ebddb5cc8"}

// newOnchainSim builds a simulator from s, with balances equal to its reserves unless balances (base, quote) are given.
func newOnchainSim(t *testing.T, address string, s onchainState, lpFeeRate, mtFeeRate string,
	balances ...string) *PoolSimulator {
	t.Helper()
	if len(balances) != 2 {
		balances = []string{s.B, s.Q}
	}
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  address,
		Exchange: "dodo-dsp",
		Type:     PoolType,
		Tokens:   []*entity.PoolToken{{Address: onchainTokens[0]}, {Address: onchainTokens[1]}},
		Extra: fmt.Sprintf(`{"i":"%s","K":"%s","B":"%s","Q":"%s","B0":"%s","Q0":"%s","R":"%d",`+
			`"mtFeeRate":"%s","lpFeeRate":"%s","bB":"%s","qB":"%s"}`,
			s.I, s.K, s.B, s.Q, s.B0, s.Q0, s.R, mtFeeRate, lpFeeRate, balances[0], balances[1]),
		StaticExtra: `{"type":"DSP"}`,
	})
	require.NoError(t, err)
	return sim
}

func onchainStateOf(sim *PoolSimulator) onchainState {
	adjusted := sim.getPMMState()
	return onchainState{
		I: sim.I.Dec(), K: sim.K.Dec(), B: sim.B.Dec(), Q: sim.Q.Dec(), B0: adjusted.B0.Dec(), Q0: adjusted.Q0.Dec(),
		R: int(sim.R),
	}
}

// replayOnchainSwap quotes tc on sim, requires the amount out the swap got, and applies it.
func replayOnchainSwap(t *testing.T, sim *PoolSimulator, tc onchainSwap) {
	t.Helper()
	in := 0
	if !tc.sellBase {
		in = 1
	}
	tokenAmountIn := pool.TokenAmount{Token: onchainTokens[in], Amount: bignumber.NewBig10(tc.amountIn)}
	res, err := sim.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: tokenAmountIn, TokenOut: onchainTokens[1-in]})
	require.NoError(t, err)
	require.Equal(t, tc.amountOut, res.TokenAmountOut.Amount.String())
	sim.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  tokenAmountIn,
		TokenAmountOut: *res.TokenAmountOut,
		Fee:            *res.Fee,
		SwapInfo:       res.SwapInfo,
	})
}

// After UpdateBalance the simulator holds the pool's post-swap state, and quotes as one built from it.
func TestPoolSimulator_OnchainSwaps(t *testing.T) {
	t.Parallel()
	for _, tc := range onchainSwaps {
		t.Run(tc.name, func(t *testing.T) {
			sim := newOnchainSim(t, tc.pool, tc.pre, tc.lpFeeRate, tc.mtFeeRate)
			replayOnchainSwap(t, sim, tc)

			require.Equal(t, tc.post, onchainStateOf(sim))
			require.Equal(t, []*big.Int{bignumber.NewBig10(tc.post.B), bignumber.NewBig10(tc.post.Q)}, sim.Info.Reserves)

			fresh := newOnchainSim(t, tc.pool, tc.post, tc.lpFeeRate, tc.mtFeeRate)
			for in := range 2 {
				params := pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{
						Token:  onchainTokens[in],
						Amount: new(big.Int).Div(fresh.Info.Reserves[in], big.NewInt(100)),
					},
					TokenOut: onchainTokens[1-in],
				}
				want, wantErr := fresh.CalcAmountOut(params)
				got, err := sim.CalcAmountOut(params)
				require.Equal(t, wantErr, err)
				if wantErr == nil {
					require.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
					require.Equal(t, want.Fee.Amount, got.Fee.Amount)
				}
			}
		})
	}
}

// The two swaps of onchainSwaps are consecutive on the pool (the first one's post-state is the second one's
// pre-state). Replayed on one simulator, the second one crosses R from the state the first one left: it must store
// the target adjusted after the first swap, not the one the tracker read before it.
func TestPoolSimulator_OnchainSwapChain(t *testing.T) {
	t.Parallel()
	first, second := onchainSwaps[0], onchainSwaps[1]
	require.Equal(t, first.post, second.pre)

	sim := newOnchainSim(t, first.pool, first.pre, first.lpFeeRate, first.mtFeeRate)
	for _, tc := range []onchainSwap{first, second} {
		replayOnchainSwap(t, sim, tc)
	}
	require.Equal(t, second.post, onchainStateOf(sim))
}

// The contract swaps balance - reserve, and a swap sets both reserves to the balances: the unsynced surplus of the
// token sold is swapped with the user's amount, the other token's joins its reserve.
func TestPoolSimulator_UnsyncedSurplus(t *testing.T) {
	t.Parallel()
	tc := onchainSwaps[0]
	reserves := []*big.Int{bignumber.NewBig10(tc.pre.B), bignumber.NewBig10(tc.pre.Q)}
	surplus := []*big.Int{
		new(big.Int).Div(reserves[0], big.NewInt(1000)), new(big.Int).Div(reserves[1], big.NewInt(1000)),
	}
	balances := []string{
		new(big.Int).Add(reserves[0], surplus[0]).String(), new(big.Int).Add(reserves[1], surplus[1]).String(),
	}

	for in := range 2 {
		t.Run(fmt.Sprintf("sell token %d", in), func(t *testing.T) {
			sim := newOnchainSim(t, tc.pool, tc.pre, tc.lpFeeRate, tc.mtFeeRate, balances...)
			synced := newOnchainSim(t, tc.pool, tc.pre, tc.lpFeeRate, tc.mtFeeRate)

			amount := new(big.Int).Div(reserves[in], big.NewInt(1000))
			tokenAmountIn := pool.TokenAmount{Token: onchainTokens[in], Amount: amount}
			got, err := sim.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: tokenAmountIn, TokenOut: onchainTokens[1-in]})
			require.NoError(t, err)
			syncedAmountIn := pool.TokenAmount{Token: onchainTokens[in], Amount: new(big.Int).Add(amount, surplus[in])}
			want, err := synced.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: syncedAmountIn, TokenOut: onchainTokens[1-in]})
			require.NoError(t, err)
			require.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
			require.Equal(t, want.Fee.Amount, got.Fee.Amount)

			sim.UpdateBalance(pool.UpdateBalanceParams{
				TokenAmountIn: tokenAmountIn, TokenAmountOut: *got.TokenAmountOut, Fee: *got.Fee, SwapInfo: got.SwapInfo,
			})
			synced.UpdateBalance(pool.UpdateBalanceParams{
				TokenAmountIn: syncedAmountIn, TokenAmountOut: *want.TokenAmountOut, Fee: *want.Fee, SwapInfo: want.SwapInfo,
			})
			wantReserves := []*big.Int{synced.Info.Reserves[0], synced.Info.Reserves[1]}
			wantReserves[1-in] = new(big.Int).Add(wantReserves[1-in], surplus[1-in])
			require.Equal(t, wantReserves, sim.Info.Reserves)
			require.Equal(t, wantReserves, []*big.Int{sim.B.ToBig(), sim.Q.ToBig()})
			require.Equal(t, synced.R, sim.R)
			require.Equal(t, shared.V2Unsynced{}, sim.unsynced, "a swap syncs both balances")
		})
	}
}

// With a balance below its reserve (e.g. a token rebasing down) the contract's input is amount - deficit, and its
// balanceOf - reserve reverts when that is not positive; the swap then syncs the other reserve down to its balance.
func TestPoolSimulator_UnsyncedDeficit(t *testing.T) {
	t.Parallel()
	tc := onchainSwaps[0]
	reserves := []*big.Int{bignumber.NewBig10(tc.pre.B), bignumber.NewBig10(tc.pre.Q)}
	deficit := []*big.Int{
		new(big.Int).Div(reserves[0], big.NewInt(1000)), new(big.Int).Div(reserves[1], big.NewInt(1000)),
	}
	balances := []string{
		new(big.Int).Sub(reserves[0], deficit[0]).String(), new(big.Int).Sub(reserves[1], deficit[1]).String(),
	}

	for in := range 2 {
		t.Run(fmt.Sprintf("sell token %d", in), func(t *testing.T) {
			sim := newOnchainSim(t, tc.pool, tc.pre, tc.lpFeeRate, tc.mtFeeRate, balances...)
			synced := newOnchainSim(t, tc.pool, tc.pre, tc.lpFeeRate, tc.mtFeeRate)
			quote := func(amount *big.Int) (*pool.CalcAmountOutResult, error) {
				return sim.CalcAmountOut(pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: onchainTokens[in], Amount: amount},
					TokenOut:      onchainTokens[1-in],
				})
			}

			_, err := quote(deficit[in])
			require.ErrorIs(t, err, shared.ErrBalanceBelowReserve, "balanceOf - reserve is zero")

			amount := new(big.Int).Mul(deficit[in], big.NewInt(3))
			tokenAmountIn := pool.TokenAmount{Token: onchainTokens[in], Amount: amount}
			got, err := quote(amount)
			require.NoError(t, err)
			syncedAmountIn := pool.TokenAmount{Token: onchainTokens[in], Amount: new(big.Int).Sub(amount, deficit[in])}
			want, err := synced.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: syncedAmountIn, TokenOut: onchainTokens[1-in]})
			require.NoError(t, err)
			require.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)

			sim.UpdateBalance(pool.UpdateBalanceParams{
				TokenAmountIn: tokenAmountIn, TokenAmountOut: *got.TokenAmountOut, Fee: *got.Fee, SwapInfo: got.SwapInfo,
			})
			synced.UpdateBalance(pool.UpdateBalanceParams{
				TokenAmountIn: syncedAmountIn, TokenAmountOut: *want.TokenAmountOut, Fee: *want.Fee, SwapInfo: want.SwapInfo,
			})
			wantReserves := []*big.Int{synced.Info.Reserves[0], synced.Info.Reserves[1]}
			wantReserves[1-in] = new(big.Int).Sub(wantReserves[1-in], deficit[1-in])
			require.Equal(t, wantReserves, sim.Info.Reserves)
			require.Equal(t, shared.V2Unsynced{}, sim.unsynced)
		})
	}

	t.Run("the balance of token out cannot pay", func(t *testing.T) {
		for in := range 2 {
			empty := []string{tc.pre.B, tc.pre.Q}
			empty[1-in] = "0"
			sim := newOnchainSim(t, tc.pool, tc.pre, tc.lpFeeRate, tc.mtFeeRate, empty...)
			_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: onchainTokens[in], Amount: new(big.Int).Div(reserves[in], big.NewInt(100))},
				TokenOut:      onchainTokens[1-in],
			})
			require.ErrorIs(t, err, shared.ErrBalanceBelowReserve)
		}
	})
}

// At R = ONE the contract prices against the targets, which sync() leaves in place when a reserve rebases down: the
// output can exceed the reserve, and the transfer out reverts. The simulator must refuse it, not wrap the reserve.
func TestPoolSimulator_OutputAboveReserve(t *testing.T) {
	t.Parallel()
	tc := onchainSwaps[0]
	s := tc.pre
	s.R, s.B0, s.Q0 = 0, s.B, new(big.Int).Mul(bignumber.NewBig10(s.Q), big.NewInt(2)).String()
	sim := newOnchainSim(t, tc.pool, s, tc.lpFeeRate, tc.mtFeeRate)

	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: onchainTokens[0], Amount: new(big.Int).Mul(bignumber.NewBig10(s.B), big.NewInt(10))},
		TokenOut:      onchainTokens[1],
	})
	require.ErrorIs(t, err, shared.ErrBalanceBelowReserve)
}

// TestPoolSimulator_EmptySideAtKZero: with k = 0, one side empty and the other above its target, the templates
// that check k == 0 first (e.g. DSP 0x585245f7 on arbitrum) pay i*amount for the empty side, while those that
// check V1 == 0 first (DSP 0xd0751f77) first pay back to the target, here 1,001,000 for 1000. The pool does not
// tell which it is, so the simulator quotes neither.
func TestPoolSimulator_EmptySideAtKZero(t *testing.T) {
	t.Parallel()
	for in, s := range []onchainState{
		{I: "1000000000000000000", K: "0", B: "0", Q: "2000000", B0: "1000000", Q0: "1000000", R: 1},
		{I: "1000000000000000000", K: "0", B: "2000000", Q: "0", B0: "1000000", Q0: "1000000", R: 2},
	} {
		sim := newOnchainSim(t, "0xabe47b36913935479557528440a7e9f0435f555f", s, "0", "0")
		_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: onchainTokens[in], Amount: big.NewInt(1000)},
			TokenOut:      onchainTokens[1-in],
		})
		require.ErrorIs(t, err, libv2.ErrEmptySideAtKZero, "sell token %d", in)
	}
}
