package balancerv1

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// While public swaps are off, every swap fails with ErrSwapNotPublic, so the pool lists no tokens to swap; with them
// on, the same pool lists the other token.
func TestCanSwapToIsEmptyWhilePublicSwapIsOff(t *testing.T) {
	const weth, wbtc = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2", "0x2260fac5e5542a773aa44fbcfedf7c193bc2c599"
	maxIn := uint256.MustFromDecimal("115792089237316195423570985008687907853269984665640564039457584007913129639935")
	for _, public := range []bool{false, true} {
		sim := PoolSimulator{
			Sim: pool.Sim{Info: pool.SimInfo{Tokens: []string{weth, wbtc}}},
			records: map[string]Record{
				weth: {Bound: true, Balance: number.NewUint256("181453339134494385762"),
					Denorm: number.NewUint256("25000000000000000000")},
				wbtc: {Bound: true, Balance: number.NewUint256("982184296"),
					Denorm: number.NewUint256("25000000000000000000")},
			},
			publicSwap:        public,
			swapFee:           number.NewUint256("4000000000000000"),
			totalAmountsIn:    map[string]*uint256.Int{weth: uint256.NewInt(0), wbtc: uint256.NewInt(0)},
			maxTotalAmountsIn: map[string]*uint256.Int{weth: maxIn, wbtc: maxIn},
		}
		for _, pair := range []struct {
			in, out string
			amount  int64
		}{{weth, wbtc, 81275824825923290}, {wbtc, weth, 437981}} {
			_, err := testutil.LegacySim{IPoolSim: &sim}.CalcAmountOut(testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: pair.in, Amount: big.NewInt(pair.amount)}, TokenOut: pair.out})
			if public {
				require.NoError(t, err)
				require.Equal(t, []string{pair.out}, sim.CanSwapTo(pair.in))
				require.Equal(t, []string{pair.out}, sim.CanSwapFrom(pair.in))
				continue
			}
			require.ErrorIs(t, err, ErrSwapNotPublic)
			require.Empty(t, sim.CanSwapTo(pair.in))
			require.Empty(t, sim.CanSwapFrom(pair.in))
		}
	}
}
