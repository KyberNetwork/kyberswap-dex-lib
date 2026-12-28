package cloberob

import (
	"context"
	"time"

	ethabi "github.com/KyberNetwork/ethrpc/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	cloberlib "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/clober-ob/libraries"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/eth"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = poolfactory.RegisterFactoryC(DexType, NewPoolFactory)

type PoolFactory struct {
	config              *Config
	bookCreatedEventIds map[common.Hash]struct{}
}

func NewPoolFactory(config *Config) *PoolFactory {
	return &PoolFactory{
		config: config,
		bookCreatedEventIds: map[common.Hash]struct{}{
			bookManagerABI.Events["Open"].ID: {},
		},
	}
}

func (f *PoolFactory) DecodePoolCreated(event types.Log) (*entity.Pool, error) {
	var p openEvent
	if err := ethabi.UnpackLog(&bookManagerABI, &p, "Open", &event); err != nil {
		return nil, err
	}

	return f.newPool(&p, event.BlockNumber)
}

func (f *PoolFactory) IsEventSupported(event common.Hash) bool {
	_, ok := f.bookCreatedEventIds[event]
	return ok
}

func (f *PoolFactory) newPool(p *openEvent, blockNumber uint64) (*entity.Pool, error) {
	staticExtraBytes, err := json.Marshal(StaticExtra{
		Base:        p.Base,
		Quote:       p.Quote,
		UnitSize:    p.UnitSize,
		MakerPolicy: cloberlib.FeePolicy(*p.MakerPolicy),
		TakerPolicy: cloberlib.FeePolicy(*p.TakerPolicy),
		Hooks:       p.Hooks,
		BookManager: f.config.BookManager,
	})
	if err != nil {
		return nil, err
	}

	return &entity.Pool{
		Address:   p.Id.Dec(),
		Exchange:  GetExchangeByHook(p.Hooks),
		Type:      DexType,
		Timestamp: time.Now().Unix(),
		Reserves:  entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{
				Address:   valueobject.ZeroToWrappedLower(p.Base.String(), f.config.ChainId),
				Swappable: true,
			},
			{
				Address:   valueobject.ZeroToWrappedLower(p.Quote.String(), f.config.ChainId),
				Swappable: true,
			},
		},
		Extra:       "{}",
		StaticExtra: string(staticExtraBytes),
		BlockNumber: blockNumber,
	}, nil
}

func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, log types.Log) ([]string, error) {
	if len(log.Topics) == 0 || eth.IsZeroAddress(log.Address) {
		return nil, nil
	}

	switch log.Topics[0] {
	case bookManagerABI.Events["Open"].ID:
		var opened openEvent
		err := ethabi.UnpackLog(&bookManagerABI, &opened, "Open", &log)
		if err != nil {
			return nil, err
		}

		return []string{opened.Id.Dec()}, nil

	case bookManagerABI.Events["Make"].ID:
		var made makeEvent
		err := ethabi.UnpackLog(&bookManagerABI, &made, "Make", &log)
		if err != nil {
			return nil, err
		}

		return []string{made.BookId.Dec()}, nil

	case bookManagerABI.Events["Take"].ID:
		var taken takeEvent
		err := ethabi.UnpackLog(&bookManagerABI, &taken, "Take", &log)
		if err != nil {
			return nil, err
		}

		return []string{taken.BookId.Dec()}, nil

	case bookManagerABI.Events["Claim"].ID:
		var claimed orderEvent
		err := ethabi.UnpackLog(&bookManagerABI, &claimed, "Claim", &log)
		if err != nil {
			return nil, err
		}

		bookId, _ := cloberlib.DecodeOrderId(&claimed.OrderId)
		return []string{bookId}, nil

	case bookManagerABI.Events["Cancel"].ID:
		var canceled orderEvent
		err := ethabi.UnpackLog(&bookManagerABI, &canceled, "Cancel", &log)
		if err != nil {
			return nil, err
		}

		bookId, _ := cloberlib.DecodeOrderId(&canceled.OrderId)
		return []string{bookId}, nil
	}

	return nil, nil
}
