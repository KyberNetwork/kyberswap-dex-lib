package fxsave

import (
	"context"
	"errors"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	config         *Config
	ethrpcClient   *ethrpc.Client
	hasInitialized bool
}

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(config *Config, ethrpcClient *ethrpc.Client) *PoolsListUpdater {
	return &PoolsListUpdater{config: config, ethrpcClient: ethrpcClient}
}

// GetNewPools emits the single deposit pool, keyed by fxBASE: the fxSAVE address already
// belongs to the erc4626 fxBASE<->fxSAVE pool.
func (u *PoolsListUpdater) GetNewPools(ctx context.Context, _ []byte) ([]entity.Pool, []byte, error) {
	if u.hasInitialized {
		return nil, nil, nil
	}

	if !common.IsHexAddress(u.config.FxSave) {
		return nil, nil, errors.New("fxsave: missing or malformed fxSave address")
	}

	var fxBase, fxUSD, usdc common.Address
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: fxABI, Target: u.config.FxSave, Method: "base",
	}, []any{&fxBase}).Aggregate(); err != nil {
		return nil, nil, err
	}
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI: fxABI, Target: hexutil.Encode(fxBase[:]), Method: "yieldToken",
	}, []any{&fxUSD}).AddCall(&ethrpc.Call{
		ABI: fxABI, Target: hexutil.Encode(fxBase[:]), Method: "stableToken",
	}, []any{&usdc}).Aggregate(); err != nil {
		return nil, nil, err
	}

	fxSave := common.HexToAddress(u.config.FxSave)
	u.hasInitialized = true

	return []entity.Pool{{
		Address:   hexutil.Encode(fxBase[:]),
		Exchange:  u.config.DexId,
		Type:      DexType,
		Timestamp: time.Now().Unix(),
		Tokens: []*entity.PoolToken{
			{Address: hexutil.Encode(fxUSD[:]), Swappable: true},
			{Address: hexutil.Encode(usdc[:]), Swappable: true},
			{Address: hexutil.Encode(fxSave[:]), Swappable: true},
		},
		Reserves: entity.PoolReserves{"0", "0", "0"},
	}}, nil, nil
}
