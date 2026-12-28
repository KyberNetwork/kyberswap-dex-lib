package v3

import (
	"context"
	"time"

	ethabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

var _ = poolfactory.RegisterFactoryC(DexType, NewPoolFactory)

type poolCreatedEvent struct {
	Token0, Token1 common.Address
	Fee            uint32
	TickSpacing    int32
	Pool           common.Address
}

type PoolFactory struct {
	config              *Config
	poolCreatedEventIds map[common.Hash]struct{}
}

func NewPoolFactory(config *Config) *PoolFactory {
	return &PoolFactory{
		config: config,
		poolCreatedEventIds: map[common.Hash]struct{}{
			factoryABI.Events["PoolCreated"].ID: {},
		},
	}
}

func (f *PoolFactory) DecodePoolCreated(event ethtypes.Log) (*entity.Pool, error) {
	if len(event.Data) == 0 { // UnpackLog skips empty data, which would leave the integers zero
		return nil, uniswapv3.ErrMalformedLog
	}
	var p poolCreatedEvent
	if err := ethabi.UnpackLog(&factoryABI, &p, "PoolCreated", &event); err != nil {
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

	staticExtraBytes, err := json.Marshal(StaticExtra{
		TickSpacing: uint64(max(p.TickSpacing, -p.TickSpacing)),
	})
	if err != nil {
		return nil, err
	}

	return &entity.Pool{
		Address:     poolAddress,
		Exchange:    f.config.DexID,
		Type:        DexType,
		SwapFee:     float64(p.Fee),
		Timestamp:   time.Now().Unix(),
		Reserves:    reserves,
		Tokens:      []*entity.PoolToken{&token0, &token1},
		StaticExtra: string(staticExtraBytes),
		BlockNumber: blockNumber,
	}, nil
}
