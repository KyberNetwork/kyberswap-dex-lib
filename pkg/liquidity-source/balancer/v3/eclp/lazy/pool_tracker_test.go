package lazy

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	eclp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/eclp"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
)

func TestBuildPoolStateDisablesUnreviewedRateProvider(t *testing.T) {
	newRes := func() *eclp.RpcResult {
		res := &eclp.RpcResult{
			RpcResult: shared.RpcResult{
				StaticSwapFeePercentage: big.NewInt(1e15),
				Buffers:                 func() []*shared.ExtraBuffer { return nil },
				BlockNumber:             100,
			},
		}
		res.PoolData.BalancesRaw = []*big.Int{big.NewInt(1000), big.NewInt(2000)}
		res.PoolData.BalancesLiveScaled18 = []*big.Int{big.NewInt(1000), big.NewInt(2000)}
		res.PoolData.DecimalScalingFactors = []*big.Int{big.NewInt(1), big.NewInt(1)}
		res.PoolData.TokenRates = []*big.Int{big.NewInt(1e18), big.NewInt(1e18)}
		res.ECLPParamsRpc.Params.Alpha = big.NewInt(95e16)
		res.ECLPParamsRpc.Params.Beta = big.NewInt(105e16)
		res.ECLPParamsRpc.Params.C = big.NewInt(707106781186547524)
		res.ECLPParamsRpc.Params.S = big.NewInt(707106781186547524)
		res.ECLPParamsRpc.Params.Lambda = big.NewInt(1e18)
		res.ECLPParamsRpc.D.TauAlpha.X = big.NewInt(0)
		res.ECLPParamsRpc.D.TauAlpha.Y = big.NewInt(0)
		res.ECLPParamsRpc.D.TauBeta.X = big.NewInt(0)
		res.ECLPParamsRpc.D.TauBeta.Y = big.NewInt(0)
		res.ECLPParamsRpc.D.U = big.NewInt(0)
		res.ECLPParamsRpc.D.V = big.NewInt(0)
		res.ECLPParamsRpc.D.W = big.NewInt(0)
		res.ECLPParamsRpc.D.Z = big.NewInt(0)
		res.ECLPParamsRpc.D.DSq = big.NewInt(0)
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
