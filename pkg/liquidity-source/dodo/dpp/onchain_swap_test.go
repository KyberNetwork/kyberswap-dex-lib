package dpp

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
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

// onchainSwaps are DPP swaps on Arbitrum (WETH/USDC). pre and post are the pool state right before and right
// after the swap, read at its index in its block; the fee rates are getUserFeeRate of the tx origin, the ones its
// swap paid. The pool's balances equal its reserves before each swap. A DPP/DSP stores R, and the target of the token sold when R changes; the tracker stores
// the adjusted targets, so the replay compares those.
var onchainSwaps = []onchainSwap{
	{
		// sellBase crossing R ABOVE_ONE -> BELOW_ONE: block 529922502, tx index 29
		name: "0xdf355320987b000ae1159da7699f59d26b0a54a74dd18a2bceb52dcad4aad663",
		pool: "0x1666ea6e83bcc3473111732ef086ba47e6eddeb7", lpFeeRate: "698200590000000", mtFeeRate: "0",
		sellBase: true, amountIn: "765458055850643137", amountOut: "1239168334",
		pre:  onchainState{I: "1619990000", K: "250000000000000", B: "212260787078157243412", Q: "346117183448", B0: "212550449644536150566", Q0: "345647932827", R: 1},
		post: onchainState{I: "1619990000", K: "250000000000000", B: "213026245134007886549", Q: "344878015114", B0: "212550449644536150566", Q0: "345648798618", R: 2},
	},
	{
		// sellQuote crossing R BELOW_ONE -> ABOVE_ONE: block 529911248, tx index 1
		name: "0x7ea0c3fe443295b2e184618cddc263efb3edefa0d69c4e923ae83d7362d3496f",
		pool: "0x1666ea6e83bcc3473111732ef086ba47e6eddeb7", lpFeeRate: "523198440000000", mtFeeRate: "0",
		sellBase: false, amountIn: "1000000000", amountOut: "608453260965540554",
		pre:  onchainState{I: "1642652300", K: "250000000000000", B: "212996650620676354002", Q: "344908942713", B0: "212546774216517656031", Q0: "345647932827", R: 2},
		post: onchainState{I: "1642652300", K: "250000000000000", B: "212388197359710813448", Q: "345908942713", B0: "212547092724957580831", Q0: "345647932827", R: 1},
	},
}

var onchainTokens = []string{"0x82af49447d8a07e3bd95bd0d56f35241523fbab1", "0xaf88d065e77c8cc2239327c5edb3a432268e5831"}

// newOnchainSim builds a simulator from s, with balances equal to its reserves unless balances (base, quote) are given.
func newOnchainSim(t *testing.T, address string, s onchainState, lpFeeRate, mtFeeRate string,
	balances ...string) *PoolSimulator {
	t.Helper()
	if len(balances) != 2 {
		balances = []string{s.B, s.Q}
	}
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  address,
		Exchange: "dodo-dpp",
		Type:     PoolType,
		Tokens:   []*entity.PoolToken{{Address: onchainTokens[0]}, {Address: onchainTokens[1]}},
		Extra: fmt.Sprintf(`{"i":"%s","K":"%s","B":"%s","Q":"%s","B0":"%s","Q0":"%s","R":"%d",`+
			`"mtFeeRate":"%s","lpFeeRate":"%s","bB":"%s","qB":"%s"}`,
			s.I, s.K, s.B, s.Q, s.B0, s.Q0, s.R, mtFeeRate, lpFeeRate, balances[0], balances[1]),
		StaticExtra: `{"type":"DPP"}`,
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

// The DPP checks its min swap amount against baseInput/quoteInput: the user's amount plus the unsynced surplus.
func TestPoolSimulator_MinSwapAmountWithSurplus(t *testing.T) {
	t.Parallel()
	tc := onchainSwaps[0]
	const minAmount, surplus = 1000, 400
	for in := range 2 {
		s := tc.pre
		balances := []string{s.B, s.Q}
		balances[in] = new(big.Int).Add(bignumber.NewBig10(balances[in]), big.NewInt(surplus)).String()
		sim := newOnchainSim(t, tc.pool, s, tc.lpFeeRate, tc.mtFeeRate, balances...)
		sim.MinBaseSwapAmount, sim.MinQuoteSwapAmount = uint256.NewInt(minAmount), uint256.NewInt(minAmount)

		quote := func(amount int64) error {
			_, err := sim.CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: onchainTokens[in], Amount: big.NewInt(amount)},
				TokenOut:      onchainTokens[1-in],
			})
			return err
		}
		require.NoError(t, quote(minAmount-surplus), "amount + surplus reaches the minimum")
		require.ErrorIs(t, quote(minAmount-surplus-1), []error{
			shared.ErrBaseSwapAmountTooSmall, shared.ErrQuoteSwapAmountTooSmall,
		}[in])
	}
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
