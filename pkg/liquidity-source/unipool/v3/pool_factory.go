package unipoolv3

import (
	"context"
	"errors"
	"time"

	ethabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

var _ = poolfactory.RegisterFactory(DexType, NewPoolFactory)

// PoolFactory decodes the factory's PairCreated logs into pools, purely from log data (live discovery and
// backfill alike). Reserves and state are left empty; the tracker fills them on its first pass.
type PoolFactory struct {
	config  *Config
	factory common.Address
}

func NewPoolFactory(params poolfactory.PoolsDecoderParams[Config]) (*PoolFactory, error) {
	cfg := params.Cfg
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolFactory{config: cfg, factory: common.HexToAddress(cfg.FactoryAddress)}, nil
}

func (f *PoolFactory) IsEventSupported(event common.Hash) bool {
	return event == factoryABI.Events[factoryEventPairCreated].ID
}

// SupportedEventTopics narrows a backfill scan to PairCreated.
func (f *PoolFactory) SupportedEventTopics() []common.Hash {
	return []common.Hash{factoryABI.Events[factoryEventPairCreated].ID}
}

// DecodePoolCreated decodes
//
//	event PairCreated(address indexed token0, address indexed token1, address pair, uint24 tier, uint256 salt,
//	    uint256 totalPairs)
//
// token0 and token1 are in the pair's own order: it stores them as created, not sorted.
func (f *PoolFactory) DecodePoolCreated(event types.Log) (*entity.Pool, error) {
	ev := factoryABI.Events[factoryEventPairCreated]
	if event.Address != f.factory || len(event.Topics) != 3 || event.Topics[0] != ev.ID {
		return nil, errors.New("event is not supported")
	}
	var data struct {
		Pair             common.Address
		Tier             uint32 // uint24
		Salt, TotalPairs uint256.Int
	}
	if err := ethabi.UnpackArgs(ev.Inputs, &data, event.Data); err != nil {
		return nil, err
	}
	staticExtra, err := json.Marshal(StaticExtra{CreationBlock: event.BlockNumber})
	if err != nil {
		return nil, err
	}
	pair := data.Pair
	return &entity.Pool{
		Address:   hexutil.Encode(pair[:]),
		Exchange:  f.config.DexID,
		Type:      DexType,
		Timestamp: time.Now().Unix(),
		Reserves:  entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: hexutil.Encode(event.Topics[1][12:]), Swappable: true},
			{Address: hexutil.Encode(event.Topics[2][12:]), Swappable: true},
		},
		Extra:       "{}",
		StaticExtra: string(staticExtra),
		BlockNumber: event.BlockNumber,
	}, nil
}

// DecodePoolAddressesFromFactoryLog returns nothing: the factory emits no log that changes a pair's state.
func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, _ types.Log) ([]string, error) {
	return nil, nil
}
