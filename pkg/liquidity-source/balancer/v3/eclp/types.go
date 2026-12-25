package eclp

import (
	"errors"

	"github.com/KyberNetwork/int256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
)

// ErrECLPParamsNotRead: the getECLPParams read failed.
var ErrECLPParamsNotRead = errors.New("eclp params not read")

type Extra struct {
	*shared.Extra
	ECLPParams *ECLPParams `json:"eclp"`
}

type ECLPParams struct {
	Params math.ECLParams        `json:"p"`
	D      math.ECLDerivedParams `json:"d"`
}

type RpcResult struct {
	shared.RpcResult
	ECLPParamsRpc
}

type ECLPParamsRpc struct {
	Params struct {
		Alpha  *int256.Int
		Beta   *int256.Int
		C      *int256.Int
		S      *int256.Int
		Lambda *int256.Int
	}

	D struct {
		TauAlpha struct {
			X *int256.Int
			Y *int256.Int
		}
		TauBeta struct {
			X *int256.Int
			Y *int256.Int
		}
		U   *int256.Int
		V   *int256.Int
		W   *int256.Int
		Z   *int256.Int
		DSq *int256.Int
	}
}

func (p *ECLPParamsRpc) ToInt256() *ECLPParams {
	var result ECLPParams

	result.Params.Alpha = p.Params.Alpha
	result.Params.Beta = p.Params.Beta
	result.Params.C = p.Params.C
	result.Params.S = p.Params.S
	result.Params.Lambda = p.Params.Lambda

	result.D.TauAlpha = &math.Vector2{
		X: p.D.TauAlpha.X,
		Y: p.D.TauAlpha.Y,
	}
	result.D.TauBeta = &math.Vector2{
		X: p.D.TauBeta.X,
		Y: p.D.TauBeta.Y,
	}
	result.D.U = p.D.U
	result.D.V = p.D.V
	result.D.W = p.D.W
	result.D.Z = p.D.Z
	result.D.DSq = p.D.DSq

	return &result
}
