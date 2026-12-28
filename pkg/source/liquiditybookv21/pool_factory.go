package liquiditybookv21

import (
	"context"
	"errors"
	"time"

	ethabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

var _ = poolfactory.RegisterFactoryC(DexTypeLiquidityBookV21, NewPoolFactory)

type PoolFactory struct {
	config              *Config
	poolCreatedEventIds map[common.Hash]struct{}
}

func NewPoolFactory(config *Config) *PoolFactory {
	return &PoolFactory{
		config: config,
		poolCreatedEventIds: map[common.Hash]struct{}{
			factoryABI.Events["LBPairCreated"].ID:  {},
			factoryABI.Events["LBPairCreated0"].ID: {},
		},
	}
}

func (f *PoolFactory) DecodePoolCreated(event ethtypes.Log) (*entity.Pool, error) {
	switch event.Topics[0] {
	case factoryABI.Events["LBPairCreated"].ID:
		var p lbPairCreated
		if err := ethabi.UnpackLog(&factoryABI, &p, "LBPairCreated", &event); err != nil {
			return nil, err
		}
		return f.newPool(p.LBPair, p.TokenX, p.TokenY, event.BlockNumber)
	case factoryABI.Events["LBPairCreated0"].ID:
		var p lbPairCreated
		if err := ethabi.UnpackLog(&factoryABI, &p, "LBPairCreated0", &event); err != nil {
			return nil, err
		}
		return f.newPool(p.LBPair, p.TokenX, p.TokenY, event.BlockNumber)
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

func (f *PoolFactory) newPool(pair, tokenX, tokenY common.Address, blockNbr uint64) (*entity.Pool, error) {
	token0 := entity.PoolToken{
		Address:   hexutil.Encode(tokenX[:]),
		Swappable: true,
	}
	token1 := entity.PoolToken{
		Address:   hexutil.Encode(tokenY[:]),
		Swappable: true,
	}

	return &entity.Pool{
		Address:     hexutil.Encode(pair[:]),
		Exchange:    f.config.DexID,
		Type:        DexTypeLiquidityBookV21,
		Timestamp:   time.Now().Unix(),
		Reserves:    entity.PoolReserves{"0", "0"},
		Tokens:      []*entity.PoolToken{&token0, &token1},
		BlockNumber: blockNbr,
	}, nil
}
