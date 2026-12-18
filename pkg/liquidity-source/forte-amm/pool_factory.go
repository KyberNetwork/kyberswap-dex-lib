package forteamm

import (
	"context"
	"math/big"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

// PoolFactory decodes ALTBCFactory.PoolCreated(address). The event has no tokens, so the pool's
// xToken()/yToken() are read at the event block.
type PoolFactory struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = poolfactory.RegisterFactoryCE(DexType, NewPoolFactory)

func NewPoolFactory(config *Config, ethrpcClient *ethrpc.Client) *PoolFactory {
	return &PoolFactory{config: config, ethrpcClient: ethrpcClient}
}

func (f *PoolFactory) IsEventSupported(hash common.Hash) bool { return hash == poolCreatedTopic }

func (f *PoolFactory) SupportedEventTopics() []common.Hash {
	return []common.Hash{poolCreatedTopic}
}

func (f *PoolFactory) DecodePoolCreated(event types.Log) (*entity.Pool, error) {
	if !strings.EqualFold(hexutil.Encode(event.Address[:]), f.config.Factory) ||
		len(event.Topics) == 0 || event.Topics[0] != poolCreatedTopic {
		return nil, nil
	}
	vals, err := factoryABI.Events[eventPoolCreated].Inputs.Unpack(event.Data)
	if err != nil || len(vals) != 1 {
		return nil, ErrInvalidEvent
	}
	poolAddr, ok := vals[0].(common.Address)
	if !ok {
		return nil, ErrInvalidEvent
	}
	var xToken, yToken common.Address
	pinned := new(big.Int).SetUint64(event.BlockNumber)
	hexPool := hexutil.Encode(poolAddr[:])
	if _, err = f.ethrpcClient.NewRequest().SetContext(context.Background()).SetBlockNumber(pinned).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: hexPool, Method: methodXToken}, []any{&xToken}).
		AddCall(&ethrpc.Call{ABI: poolABI, Target: hexPool, Method: methodYToken}, []any{&yToken}).
		Aggregate(); err != nil {
		return nil, err
	}
	return &entity.Pool{
		Address:     hexPool,
		Exchange:    f.config.DexID,
		Type:        DexType,
		Timestamp:   time.Now().Unix(),
		Reserves:    entity.PoolReserves{"0", "0"},
		BlockNumber: event.BlockNumber,
		Tokens: []*entity.PoolToken{
			{Address: hexutil.Encode(xToken[:]), Swappable: true},
			{Address: hexutil.Encode(yToken[:]), Swappable: true},
		},
	}, nil
}

// DecodePoolAddressesFromFactoryLog: the factory only emits PoolCreated, which is not a state update.
func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, _ types.Log) ([]string, error) {
	return nil, nil
}
