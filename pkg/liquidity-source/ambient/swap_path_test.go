package ambient

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Ethereum mainnet CrocSwapDex slots at block 26633718: proxyPaths_[1] (slot 2) and the
// packed flags (slot 0) were both zero, so every userCmd(1, ...) swap reverted in assertProxy.
func TestIsSwapPathOpen(t *testing.T) {
	t.Parallel()

	hotPathOnly := new(big.Int).Lsh(big.NewInt(1), 8*22) // hotPathOpen_ set, safe mode off
	safeMode := new(big.Int).Lsh(big.NewInt(1), 8*inSafeModeByte)
	swapProxy, _ := new(big.Int).SetString("f4c1ae63429721186af767dcd0d485d00ecfd5d2", 16)

	require.False(t, isSwapPathOpen(uint256.MustFromBig(big.NewInt(0)), uint256.MustFromBig(big.NewInt(0))), "mainnet: swap sidecar unset")
	require.False(t, isSwapPathOpen(uint256.MustFromBig(hotPathOnly), uint256.MustFromBig(big.NewInt(0))), "hot path open does not help userCmd")
	require.True(t, isSwapPathOpen(uint256.MustFromBig(big.NewInt(0)), uint256.MustFromBig(swapProxy)), "hot path closed is fine when the sidecar is set")
	require.True(t, isSwapPathOpen(uint256.MustFromBig(hotPathOnly), uint256.MustFromBig(swapProxy)))
	require.False(t, isSwapPathOpen(uint256.MustFromBig(safeMode), uint256.MustFromBig(swapProxy)), "safe mode only allows boot/safe-mode paths")
}

// The tracker publishes zero reserves for a closed swap path; the simulator must then refuse
// every quote in both directions instead of returning a route that reverts on-chain.
func TestCalcAmountOut_ZeroReservesRejects(t *testing.T) {
	t.Parallel()

	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(pepePepePoolJSON), &ep))
	ep.Reserves = entity.PoolReserves{"0", "0"}
	sim, err := NewPoolSimulator(ep)
	require.NoError(t, err)

	for _, dir := range [][2]string{{ep.Tokens[0].Address, ep.Tokens[1].Address}, {ep.Tokens[1].Address, ep.Tokens[0].Address}} {
		_, err = sim.CalcAmountOut(testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: dir[0], Amount: big.NewInt(1e12)},
			TokenOut:      dir[1],
		})
		require.ErrorIs(t, err, ErrInsufficientFund)
	}
}
