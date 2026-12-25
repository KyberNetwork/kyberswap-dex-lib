package maplesyrup

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/erc4626"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// A stored null liquidityCap panics the simulator, so a failed pool manager call must not update the pool.
func TestPoolTracker_FailedPoolManagerCall(t *testing.T) {
	t.Parallel()
	const vault = "0x0000000000000000000000000000000000000001"
	amount := uint256.NewInt(1e18).ToBig()
	responder := testutil.NewMethodResponder(t, erc4626.ABI, poolManagerABI).
		Set(erc4626.Erc4626MethodMaxDeposit, amount).
		Set(erc4626.Erc4626MethodTotalAssets, amount).
		Set(erc4626.Erc4626MethodTotalSupply, amount).
		Set(erc4626.Erc4626MethodPreviewDeposit, amount).
		Set(poolManagerMethodActive, true) // liquidityCap reverts
	tracker := NewPoolTracker(&Config{Vaults: map[string]VaultCfg{vault: {
		Gas:         erc4626.GasCfg{Deposit: 1},
		PoolManager: common.HexToAddress("0x2").Hex(),
	}}}, testutil.NewMulticallStub(t, responder.Respond).Client())

	_, err := tracker.GetNewPoolState(t.Context(), entity.Pool{
		Address: vault,
		Tokens:  []*entity.PoolToken{{Address: vault}, {Address: "0x0000000000000000000000000000000000000003"}},
		Extra:   "{}",
	}, pool.GetNewPoolStateParams{})

	require.ErrorIs(t, err, ErrStateRead)
}
