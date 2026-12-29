package v2

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"os"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/euler-swap/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/euler-swap/v2/hooks"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestIntegration_V2_ComputeQuote(t *testing.T) {
	if os.Getenv("CI") != "" {
		t.Skip("Skipping testing in CI environment")
	}

	rpcClient := ethrpc.New("https://ethereum-rpc.kyberswap.com")
	rpcClient.SetMulticallContract(common.HexToAddress("0xcA11bde05977b3631167028862bE2a173976CA11"))

	config := shared.Config{
		FactoryAddress: "0x5fccb84363f020c0cade052c9c654aabf932814a",
	}

	updater := NewPoolsListUpdater(&config, rpcClient)
	tracker, err := NewPoolTracker(&config, rpcClient)
	require.NoError(t, err)

	ctx := context.Background()
	metadata := []byte(`{"offset": 0}`)
	pools, _, err := updater.GetNewPools(ctx, metadata)
	require.NoError(t, err)

	if len(pools) == 0 {
		t.Skip("No pools found")
	}

	for _, p := range pools {
		t.Run(p.Address, func(t *testing.T) {
			updatedPool, err := tracker.GetNewPoolState(ctx, p, pool.GetNewPoolStateParams{})
			require.NoError(t, err)

			simulator, err := NewPoolSimulator(updatedPool)
			require.NoError(t, err)

			// Whitelist swap hooks revert inside beforeSwap for any
			// non-whitelisted taker during execution, while on-chain
			// computeQuote is a read-only view that never reaches beforeSwap.
			// Such pools must fail quoting here and cannot be validated
			// against computeQuote.
			if _, gated := simulator.hook.(*hooks.WhitelistHook); gated {
				_, simErr := testutil.LegacySim{IPoolSim: simulator}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{
						Token:  updatedPool.Tokens[0].Address,
						Amount: bignumber.TenPowInt(6),
					},
					TokenOut: updatedPool.Tokens[1].Address,
				})
				require.Error(t, simErr)
				assert.True(t,
					errors.Is(simErr, hooks.ErrSwapperNotAuthorized) || errors.Is(simErr, hooks.ErrPoolDisabled),
					"Pool %s is whitelist-gated, quotes must be rejected", updatedPool.Address)
				fmt.Printf("Pool: %s - gated by whitelist swap hook (%v), skipping computeQuote comparison\n",
					updatedPool.Address, simErr)
				return
			}

			amounts := []*big.Int{
				bignumber.TenPowInt(18),
				bignumber.TenPowInt(15),
				bignumber.TenPowInt(12),
				bignumber.TenPowInt(10),
				bignumber.TenPowInt(6),
			}

			for i := 0; i < len(updatedPool.Tokens); i++ {
				for j := 0; j < len(updatedPool.Tokens); j++ {
					if i == j {
						continue
					}
					tokenIn := updatedPool.Tokens[i].Address
					tokenOut := updatedPool.Tokens[j].Address

					for _, amountIn := range amounts {
						res, simErr := testutil.LegacySim{IPoolSim: simulator}.CalcAmountOut(testutil.CalcAmountOutParams{
							TokenAmountIn: pool.TokenAmount{
								Token:  tokenIn,
								Amount: amountIn,
							},
							TokenOut: tokenOut,
						})

						// On-chain computeQuote
						var amountOutOnChain *big.Int
						req := rpcClient.NewRequest().SetContext(ctx)
						req.AddCall(&ethrpc.Call{
							ABI:    poolABI,
							Target: updatedPool.Address,
							Method: "computeQuote",
							Params: []any{
								common.HexToAddress(tokenIn),
								common.HexToAddress(tokenOut),
								amountIn,
								true,
							},
						}, []any{&amountOutOnChain})

						_, rpcErr := req.Call()

						if simErr != nil {
							if simErr == shared.ErrInsolvency {
								fmt.Printf("Pool: %s, Direction: %d->%d, Amount: %s - Skip solvency error\n",
									updatedPool.Address, i, j, amountIn.String())
								continue
							}
							if simErr == shared.ErrCurveViolation {
								fmt.Printf("Pool: %s, Direction: %d->%d, Amount: %s - Skip curve violation error\n",
									updatedPool.Address, i, j, amountIn.String())
								continue
							}
							assert.Error(t, rpcErr, fmt.Sprintf("Pool: %s, Direction: %d->%d, Amount: %s - Simulator failed (%v) but on-chain succeeded",
								updatedPool.Address, i, j, amountIn.String(), simErr))
							continue
						}

						require.NoError(t, rpcErr, fmt.Sprintf("Pool: %s, Direction: %d->%d, Amount: %s - Simulator succeeded but on-chain failed",
							updatedPool.Address, i, j, amountIn.String()))

						fmt.Printf("Pool: %s, Direction: %d->%d, In: %s, Out Sim: %s, Out On-chain: %s\n",
							updatedPool.Address, i, j, amountIn.String(), res.TokenAmountOut.Amount.String(), amountOutOnChain.String())

						diff := new(big.Int).Abs(new(big.Int).Sub(res.TokenAmountOut.Amount, amountOutOnChain))
						if amountOutOnChain.Sign() > 0 {
							bps := new(big.Int).Div(new(big.Int).Mul(diff, big.NewInt(10000)), amountOutOnChain)
							assert.Less(t, bps.Int64(), int64(10), "Difference should be less than 10 BPS")
						} else {
							assert.Equal(t, "0", res.TokenAmountOut.Amount.String())
						}
					}
				}
			}
		})
	}
}
