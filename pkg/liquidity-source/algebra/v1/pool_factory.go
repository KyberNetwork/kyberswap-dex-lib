package algebrav1

import (
	"context"
	"time"

	ethabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

var _ = poolfactory.RegisterFactoryC(DexTypeAlgebraV1, NewPoolFactory)

type poolCreatedEvent struct {
	Token0, Token1, Pool common.Address
}

type PoolFactory struct {
	config              *Config
	poolCreatedEventIds map[common.Hash]struct{}
}

func NewPoolFactory(config *Config) *PoolFactory {
	return &PoolFactory{
		config: config,
		poolCreatedEventIds: map[common.Hash]struct{}{
			algebraV1FactoryABI.Events["Pool"].ID: {},
		},
	}
}

func (f *PoolFactory) DecodePoolCreated(event ethtypes.Log) (*entity.Pool, error) {
	var p poolCreatedEvent
	if err := ethabi.UnpackLog(&algebraV1FactoryABI, &p, "Pool", &event); err != nil {
		return nil, err
	}

	return f.newPool(&p, event.BlockNumber)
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

func (f *PoolFactory) newPool(p *poolCreatedEvent, blockNumber uint64) (*entity.Pool, error) {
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

	return &entity.Pool{
		Address:     poolAddress,
		Exchange:    f.config.DexID,
		Type:        DexTypeAlgebraV1,
		Timestamp:   time.Now().Unix(),
		Reserves:    reserves,
		Tokens:      []*entity.PoolToken{&token0, &token1},
		BlockNumber: blockNumber,
	}, nil
}
