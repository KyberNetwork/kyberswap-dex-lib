package dvm

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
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

// onchainSwaps are DVM swaps on Arbitrum (WETH/USDC.e). pre and post are the pool state right before and right
// after the swap, read at its index in its block; the fee rates are getUserFeeRate of the tx origin, the ones its
// swap paid. The pool's balances equal its reserves before each swap.
var onchainSwaps = []onchainSwap{
	{
		// sellBase, mt fee 0.06%: block 530002991, tx index 9
		name: "0x7deab517f81a62c812944593b3641162957a317e50f5df0bde84e93db2b8d73c",
		pool: "0x8e0dbba493a4b7d54d431351d85b07b0ff5035bb", lpFeeRate: "2400000000000000", mtFeeRate: "600000000000000",
		sellBase: true, amountIn: "758939344226720", amountOut: "1198923",
		pre:  onchainState{I: "1", K: "1000000000000000000", B: "128958784106892737", Q: "205531034", B0: "5148368301529012639825", Q0: "0", R: 1},
		post: onchainState{I: "1", K: "1000000000000000000", B: "129717723451119457", Q: "204331390", B0: "5148404663556973882998", Q0: "0", R: 1},
	},
	{
		// sellQuote, mt fee 0.06%: block 529878516, tx index 2
		name: "0xa0b58ef45a7e23445dd38edb8b6b62eb1e2802dc8b7552d5e0a82ddc4b93acf6",
		pool: "0x8e0dbba493a4b7d54d431351d85b07b0ff5035bb", lpFeeRate: "2400000000000000", mtFeeRate: "600000000000000",
		sellBase: false, amountIn: "1619143", amountOut: "1009601188755542",
		pre:  onchainState{I: "1", K: "1000000000000000000", B: "129255144681271299", Q: "205046142", B0: "5148197177800940045145", Q0: "0", R: 1},
		post: onchainState{I: "1", K: "1000000000000000000", B: "128244935909052113", Q: "206665285", B0: "5148245960123135865190", Q0: "0", R: 1},
	},
}

var onchainTokens = []string{"0x82af49447d8a07e3bd95bd0d56f35241523fbab1", "0xff970a61a04b1ca14834a43f5de4533ebddb5cc8"}

// newOnchainSim builds a simulator from s, with balances equal to its reserves unless balances (base, quote) are given.
func newOnchainSim(t *testing.T, address string, s onchainState, lpFeeRate, mtFeeRate string,
	balances ...string) *PoolSimulator {
	t.Helper()
	if len(balances) != 2 {
		balances = []string{s.B, s.Q}
	}
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  address,
		Exchange: "dodo-dvm",
		Type:     PoolType,
		Tokens:   []*entity.PoolToken{{Address: onchainTokens[0]}, {Address: onchainTokens[1]}},
		Extra: fmt.Sprintf(`{"i":"%s","K":"%s","B":"%s","Q":"%s","B0":"%s","Q0":"%s","R":"%d",`+
			`"mtFeeRate":"%s","lpFeeRate":"%s","bB":"%s","qB":"%s"}`,
			s.I, s.K, s.B, s.Q, s.B0, s.Q0, s.R, mtFeeRate, lpFeeRate, balances[0], balances[1]),
		StaticExtra: `{"type":"DVM"}`,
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

// TestPoolSimulator_EmptySideAtKZero: with k = 0 and no base, DVM 0x790b4a80 (arbitrum) adjusts the base target to
// 0 and reverts TARGET_IS_ZERO on a sellBase, while DVM 0x8319b708 adjusts it to Q/i and completes it. The
// simulator quotes neither.
func TestPoolSimulator_EmptySideAtKZero(t *testing.T) {
	t.Parallel()
	s := onchainState{I: "1000000000000000000", K: "0", B: "0", Q: "1000000", B0: "0", Q0: "0", R: 1}
	sim := newOnchainSim(t, "0x8e0dbba493a4b7d54d431351d85b07b0ff5035bb", s, "0", "0")
	_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: onchainTokens[0], Amount: big.NewInt(1000)},
		TokenOut:      onchainTokens[1],
	})
	require.ErrorIs(t, err, libv2.ErrEmptySideAtKZero)
}

// TestPoolSimulator_ReserveOverflow: the contract stores the reserves after a swap as uint112 and reverts OVERFLOW
// above it, while its pricing (k = 0 at R = ONE: out = min(i * amount, Q0)) takes any amount.
func TestPoolSimulator_ReserveOverflow(t *testing.T) {
	t.Parallel()
	s := onchainState{I: "1000000000000000000", K: "0", B: "1000", Q: "1000", B0: "1000", Q0: "1000", R: 0}
	sim := newOnchainSim(t, onchainSwaps[0].pool, s, "0", "0")
	quote := func(amount *big.Int) error {
		_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: onchainTokens[0], Amount: amount},
			TokenOut:      onchainTokens[1],
		})
		return err
	}
	maxIn := new(big.Int).Sub(big256.UMaxU112.ToBig(), big.NewInt(1000))
	require.NoError(t, quote(maxIn), "base reserve at the maximum")
	require.ErrorIs(t, quote(new(big.Int).Add(maxIn, big.NewInt(1))), shared.ErrReserveOverflow)
}
