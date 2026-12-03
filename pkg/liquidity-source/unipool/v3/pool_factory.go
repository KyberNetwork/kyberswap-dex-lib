package unipoolv3

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

var _ = poolfactory.RegisterFactory(DexType, NewPoolFactory)

// PoolFactory decodes the factory's PairCreated logs into pools, purely from log data (live discovery and
// backfill alike). The factory keeps no list of its pairs to page through: its logs are the list. Reserves and
// state are left empty; the tracker fills them on its first pass.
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

func (f *PoolFactory) DecodePoolCreated(event types.Log) (*entity.Pool, error) {
	created, err := f.parsePairCreated(event)
	if err != nil {
		return nil, err
	}
	staticExtra, err := json.Marshal(StaticExtra{Factory: f.config.FactoryAddress, CreationBlock: event.BlockNumber})
	if err != nil {
		return nil, err
	}
	extra, err := json.Marshal(Extra{})
	if err != nil {
		return nil, err
	}
	return &entity.Pool{
		Address:   hexutil.Encode(created.pair[:]),
		Exchange:  f.config.DexID,
		Type:      DexType,
		Timestamp: time.Now().Unix(),
		Reserves:  entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: hexutil.Encode(created.token0[:]), Swappable: true},
			{Address: hexutil.Encode(created.token1[:]), Swappable: true},
		},
		Extra:       string(extra),
		StaticExtra: string(staticExtra),
		BlockNumber: event.BlockNumber,
	}, nil
}

// DecodePoolAddressesFromFactoryLog returns the pair a factory log creates. The factory emits no other log that
// concerns a pair's state.
func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, event types.Log) ([]string, error) {
	created, err := f.parsePairCreated(event)
	if err != nil {
		return nil, err
	}
	return []string{hexutil.Encode(created.pair[:])}, nil
}

type pairCreated struct {
	token0, token1, pair common.Address
}

// parsePairCreated decodes
//
//	event PairCreated(address indexed token0, address indexed token1, address pair, uint24 tier, uint256 salt,
//	    uint256 totalPairs)
//
// token0 and token1 in the pair's own order (the pair stores them as created, not sorted).
func (f *PoolFactory) parsePairCreated(event types.Log) (pairCreated, error) {
	ev := factoryABI.Events[factoryEventPairCreated]
	if event.Address != f.factory || len(event.Topics) != 3 || event.Topics[0] != ev.ID {
		return pairCreated{}, errors.New("event is not supported")
	}
	values, err := ev.Inputs.NonIndexed().Unpack(event.Data)
	if err != nil {
		return pairCreated{}, err
	}
	if len(values) != 4 {
		return pairCreated{}, errors.New("malformed PairCreated event data")
	}
	pair, ok := values[0].(common.Address)
	if !ok || pair == (common.Address{}) {
		return pairCreated{}, errors.New("malformed PairCreated event pair field")
	}
	if _, ok := values[3].(*big.Int); !ok {
		return pairCreated{}, errors.New("malformed PairCreated event totalPairs field")
	}
	return pairCreated{
		token0: common.BytesToAddress(event.Topics[1].Bytes()),
		token1: common.BytesToAddress(event.Topics[2].Bytes()),
		pair:   pair,
	}, nil
}
