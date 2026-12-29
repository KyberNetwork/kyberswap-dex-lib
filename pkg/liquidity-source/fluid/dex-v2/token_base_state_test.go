package dexv2

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

func TestDeployedLiquidityPermissions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*TokenBaseState, *uint256.Int, *uint256.Int, *uint256.Int, *uint256.Int)
		want   [4]bool
	}{
		{"configured", func(*TokenBaseState, *uint256.Int, *uint256.Int, *uint256.Int, *uint256.Int) {}, [4]bool{true, true, true, true}},
		{"global pause", func(_ *TokenBaseState, _, _, _, status *uint256.Int) { status.SetUint64(2) }, [4]bool{}},
		{"blanket token pause", func(_ *TokenBaseState, _, _, config, _ *uint256.Int) { config[3] |= 1 << 63 }, [4]bool{}},
		{"unconfigured supply", func(_ *TokenBaseState, supply, _, _, _ *uint256.Int) { supply.Clear() }, [4]bool{false, false, true, true}},
		{"unconfigured borrow", func(_ *TokenBaseState, _, borrow, _, _ *uint256.Int) { borrow.Clear() }, [4]bool{true, true, false, false}},
		{"blanket user supply pause", func(_ *TokenBaseState, supply, _, _, _ *uint256.Int) { supply[3] |= 1 << 63 }, [4]bool{false, false, true, true}},
		{"active decay without future credit", func(b *TokenBaseState, _, _, _, _ *uint256.Int) {
			b.DexSupplyAtLiquidity.DecayAmount.SetUint64(10)
			b.DexSupplyAtLiquidity.DecayEndTimestamp.SetUint64(101)
		}, [4]bool{true, true, true, true}},
		{"expired decay", func(b *TokenBaseState, _, _, _, _ *uint256.Int) {
			b.DexSupplyAtLiquidity.DecayAmount.SetUint64(10)
			b.DexSupplyAtLiquidity.DecayEndTimestamp.SetUint64(100)
		}, [4]bool{true, true, true, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := TokenBaseState{DexSupplyAtLiquidity: StructsUserSupplyData{DecayAmount: new(uint256.Int), DecayEndTimestamp: new(uint256.Int)}}
			supply, borrow, config, status := uint256.NewInt(1), uint256.NewInt(1), uint256.NewInt(1), uint256.NewInt(1)
			tc.mutate(&b, supply, borrow, config, status)
			got, err := liquidityPermissions(b, supply, borrow, config, status, 100)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
