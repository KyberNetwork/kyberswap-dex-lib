package forteamm

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(config *Config, ethrpcClient *ethrpc.Client) (*PoolTracker, error) {
	return &PoolTracker{config: config, ethrpcClient: ethrpcClient}, nil
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context, p entity.Pool, _ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	var (
		x      *big.Int
		tbc    tbcResult
		fees   feeInfoResult
		paused bool
		xBal   *big.Int
		yBal   *big.Int
	)
	pAddr := common.HexToAddress(p.Address)
	req := t.ethrpcClient.NewRequest().SetContext(ctx)
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: p.Address, Method: methodX}, []any{&x})
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: p.Address, Method: methodTbc}, []any{&tbc})
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: p.Address, Method: methodFeeInfo}, []any{&fees})
	req.AddCall(&ethrpc.Call{ABI: poolABI, Target: p.Address, Method: methodPaused}, []any{&paused})
	req.AddCall(&ethrpc.Call{ABI: erc20ABI, Target: p.Tokens[0].Address, Method: methodBalanceOf,
		Params: []any{pAddr}}, []any{&xBal})
	req.AddCall(&ethrpc.Call{ABI: erc20ABI, Target: p.Tokens[1].Address, Method: methodBalanceOf,
		Params: []any{pAddr}}, []any{&yBal})
	resp, err := req.Aggregate()
	if err != nil {
		return p, err
	}
	if x == nil || tbc.B == nil || tbc.Cc == nil || tbc.BigC == nil || tbc.XMin == nil || tbc.XMax == nil ||
		tbc.V == nil || fees.Collected == nil || xBal == nil || yBal == nil {
		return p, ErrInvalidState
	}
	extraBytes, err := json.Marshal(Extra{
		X:           uint256.MustFromBig(x),
		B:           uint256.MustFromBig(tbc.B),
		C:           uint256.MustFromBig(tbc.Cc),
		BigC:        uint256.MustFromBig(tbc.BigC),
		V:           uint256.MustFromBig(tbc.V),
		XMin:        uint256.MustFromBig(tbc.XMin),
		XMax:        uint256.MustFromBig(tbc.XMax),
		LpFee:       fees.LpFee,
		ProtocolFee: fees.ProtocolFee,
		Paused:      paused,
	})
	if err != nil {
		return p, err
	}
	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{xBal.String(), yBal.String()}
	p.Timestamp = time.Now().Unix()
	if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}
	return p, nil
}
