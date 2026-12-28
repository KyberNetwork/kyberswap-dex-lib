package integral

import (
	"context"
	"errors"
	"time"

	ethrpcabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
)

var _ = poolfactory.RegisterFactoryC(DexType, NewPoolFactory)

// poolCreatedEvent is the factory's Pool or CustomPool; only the latter has a Deployer.
type poolCreatedEvent struct {
	Deployer, Token0, Token1, Pool common.Address
}

type PoolFactory struct {
	config              *Config
	poolCreatedEventIds map[common.Hash]struct{}
}

func NewPoolFactory(config *Config) *PoolFactory {
	return &PoolFactory{
		config: config,
		poolCreatedEventIds: map[common.Hash]struct{}{
			factoryABI.Events["Pool"].ID:       {},
			factoryABI.Events["CustomPool"].ID: {},
		},
	}
}

func (f *PoolFactory) DecodePoolCreated(event ethtypes.Log) (*entity.Pool, error) {
	if len(event.Topics) == 0 || eth.IsZeroAddress(event.Address) {
		return nil, errors.New("event is not supported")
	}

	switch event.Topics[0] {
	case factoryABI.Events["Pool"].ID:
		var pool poolCreatedEvent
		if err := ethrpcabi.UnpackLog(&factoryABI, &pool, "Pool", &event); err != nil {
			return nil, err
		}
		return f.newPool(&pool, event.BlockNumber)
	case factoryABI.Events["CustomPool"].ID:
		var customPool poolCreatedEvent
		if err := ethrpcabi.UnpackLog(&factoryABI, &customPool, "CustomPool", &event); err != nil {
			return nil, err
		}
		return f.newCustomPool(&customPool, event.BlockNumber)
	default:
		return nil, errors.New("event is not supported")
	}
}

// DecodePoolAddressesFromFactoryLog files a factory log under the pool it creates, so the same
// message also reads the new pool's state. Without it the log is filed under the factory.
func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, event ethtypes.Log) ([]string, error) {
	if len(event.Topics) == 0 || !f.IsEventSupported(event.Topics[0]) {
		return nil, nil
	}
	p, err := f.DecodePoolCreated(event)
	if err != nil {
		return nil, err
	}
	return []string{p.Address}, nil
}

func (f *PoolFactory) IsEventSupported(event common.Hash) bool {
	_, ok := f.poolCreatedEventIds[event]
	return ok
}

func (f *PoolFactory) newPool(p *poolCreatedEvent, blockNbr uint64) (*entity.Pool, error) {
	poolAddress := hexutil.Encode(p.Pool[:])

	token0 := entity.PoolToken{
		Address:   hexutil.Encode(p.Token0[:]),
		Swappable: true,
	}
	token1 := entity.PoolToken{
		Address:   hexutil.Encode(p.Token1[:]),
		Swappable: true,
	}
	reserves := entity.PoolReserves{
		"0", "0",
	}

	staticExtraBytes, err := json.Marshal(StaticExtra{
		UseBasePluginV2: f.config.UseBasePluginV2,
	})
	if err != nil {
		return nil, err
	}

	return &entity.Pool{
		Address:     poolAddress,
		Exchange:    f.config.DexID,
		Type:        DexType,
		Timestamp:   time.Now().Unix(),
		Reserves:    reserves,
		Tokens:      []*entity.PoolToken{&token0, &token1},
		StaticExtra: string(staticExtraBytes),
		BlockNumber: blockNbr,
	}, nil
}

func (f *PoolFactory) newCustomPool(p *poolCreatedEvent, blockNbr uint64) (*entity.Pool, error) {
	poolAddress := hexutil.Encode(p.Pool[:])

	token0 := entity.PoolToken{
		Address:   hexutil.Encode(p.Token0[:]),
		Swappable: true,
	}
	token1 := entity.PoolToken{
		Address:   hexutil.Encode(p.Token1[:]),
		Swappable: true,
	}
	reserves := entity.PoolReserves{
		"0", "0",
	}

	staticExtraBytes, err := json.Marshal(StaticExtra{
		UseBasePluginV2: f.config.UseBasePluginV2,
	})
	if err != nil {
		return nil, err
	}

	return &entity.Pool{
		Address:     poolAddress,
		Exchange:    f.config.DexID,
		Type:        DexType,
		Timestamp:   time.Now().Unix(),
		Reserves:    reserves,
		Tokens:      []*entity.PoolToken{&token0, &token1},
		StaticExtra: string(staticExtraBytes),
		BlockNumber: blockNbr,
	}, nil
}
