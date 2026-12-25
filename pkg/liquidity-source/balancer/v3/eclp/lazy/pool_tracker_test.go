package lazy

import (
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	eclp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/eclp"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
)

func TestBuildPoolStateDisablesUnreviewedRateProvider(t *testing.T) {
	newRes := func() *eclp.RpcResult {
		res := &eclp.RpcResult{
			RpcResult: shared.RpcResult{
				StaticSwapFeePercentage: uint256.NewInt(1e15),
				Buffers:                 func() []*shared.ExtraBuffer { return nil },
				BlockNumber:             100,
			},
		}
		res.PoolData.BalancesRaw = []*uint256.Int{uint256.NewInt(1000), uint256.NewInt(2000)}
		res.PoolData.BalancesLiveScaled18 = []*uint256.Int{uint256.NewInt(1000), uint256.NewInt(2000)}
		res.PoolData.DecimalScalingFactors = []*uint256.Int{uint256.NewInt(1), uint256.NewInt(1)}
		res.PoolData.TokenRates = []*uint256.Int{uint256.NewInt(1e18), uint256.NewInt(1e18)}
		res.Params.Alpha = int256.NewInt(95e16)
		res.Params.Beta = int256.NewInt(105e16)
		res.Params.C = int256.NewInt(707106781186547524)
		res.Params.S = int256.NewInt(707106781186547524)
		res.Params.Lambda = int256.NewInt(1e18)
		res.D.TauAlpha.X = int256.NewInt(0)
		res.D.TauAlpha.Y = int256.NewInt(0)
		res.D.TauBeta.X = int256.NewInt(0)
		res.D.TauBeta.Y = int256.NewInt(0)
		res.D.U = int256.NewInt(0)
		res.D.V = int256.NewInt(0)
		res.D.W = int256.NewInt(0)
		res.D.Z = int256.NewInt(0)
		res.D.DSq = int256.NewInt(0)
		return res
	}

	pool := entity.Pool{
		Address:  "0x0000000000000000000000000000000000000001",
		Reserves: entity.PoolReserves{"1000", "2000"},
	}

	active, err := buildPoolState(&pool, newRes(), shared.StaticExtra{HasUnreviewedRateProvider: false})
	require.NoError(t, err)
	require.Equal(t, entity.PoolReserves{"1000", "2000"}, active.Reserves)

	disabled, err := buildPoolState(&pool, newRes(), shared.StaticExtra{HasUnreviewedRateProvider: true})
	require.NoError(t, err)
	require.Equal(t, entity.PoolReserves{"0", "0"}, disabled.Reserves)
}
