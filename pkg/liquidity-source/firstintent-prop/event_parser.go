package firstintentprop

import (
	"context"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

var (
	_ = poolfactory.RegisterFactory(DexType, func(params poolfactory.PoolsDecoderParams[Config]) (*EventParser, error) {
		return NewEventParser(params.Cfg)
	})

	_ pool.IPoolDecoder = (*EventParser)(nil)
)

// EventParser maps a log that moves a pair's quote to that pair: a new price, a listing or a
// delisting, which the price source logs, and a swap or a change of caller, which the pair logs.
// Pools are discovered by PoolsListUpdater.
//
// A pause of the price source names no pair. It is seen at the next refresh, and at the latest when
// the price expires.
type EventParser struct {
	pool.FactoryDecoder
	priceSource common.Address
}

func NewEventParser(cfg *Config) (*EventParser, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &EventParser{priceSource: common.HexToAddress(cfg.PriceSource)}, nil
}

func (p *EventParser) Decode(_ context.Context, logs []types.Log) (map[string][]types.Log, error) {
	addressLogs := make(map[string][]types.Log)
	for _, log := range logs {
		if address := p.pairOf(&log); address != "" {
			addressLogs[address] = append(addressLogs[address], log)
		}
	}
	return addressLogs, nil
}

func (p *EventParser) pairOf(log *types.Log) string {
	if len(log.Topics) < 2 {
		return ""
	}
	switch log.Topics[0] {
	case priceSourceABI.Events["PriceWritten"].ID, priceSourceABI.Events["PairListed"].ID,
		priceSourceABI.Events["PairDelisted"].ID:
		if log.Address == p.priceSource {
			return hexutil.Encode(log.Topics[1][12:])
		}
	case pairABI.Events["Swapped"].ID, pairABI.Events["CallerSet"].ID:
		return hexutil.Encode(log.Address[:])
	}
	return ""
}
