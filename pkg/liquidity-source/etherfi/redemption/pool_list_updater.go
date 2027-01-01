package redemption

import (
	"context"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// PoolsListUpdater lists the redemption manager as one pool: [eETH, weETH, stETH, WETH].
type PoolsListUpdater struct {
	config       *Config
	ethrpcClient *ethrpc.Client
	initialized  bool
}

var _ = poollist.RegisterFactoryCE1(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolsListUpdater, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolsListUpdater{config: cfg, ethrpcClient: ethrpcClient}, nil
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadata []byte) ([]entity.Pool, []byte, error) {
	if u.initialized {
		return nil, metadata, nil
	}
	var eeth, weeth, steth common.Address
	manager := u.config.RedemptionManager
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: managerABI, Target: manager, Method: "eEth"}, []any{&eeth}).
		AddCall(&ethrpc.Call{ABI: managerABI, Target: manager, Method: "weEth"}, []any{&weeth}).
		AddCall(&ethrpc.Call{ABI: managerABI, Target: manager, Method: "lido"}, []any{&steth}).
		Aggregate(); err != nil {
		return nil, metadata, err
	}
	tokens := []string{hexutil.Encode(eeth[:]), hexutil.Encode(weeth[:]), hexutil.Encode(steth[:]),
		valueobject.LowerWrapped(u.config.ChainID)}
	pool := entity.Pool{
		Address:  manager,
		Exchange: u.config.DexID,
		Type:     DexType,
		Reserves: entity.PoolReserves{"0", "0", "0", "0"},
		Extra:    "{}",
	}
	for _, token := range tokens {
		pool.Tokens = append(pool.Tokens, &entity.PoolToken{Address: token, Swappable: true})
	}
	u.initialized = true
	return []entity.Pool{pool}, metadata, nil
}
