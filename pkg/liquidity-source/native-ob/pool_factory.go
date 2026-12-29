package nativeob

import (
	"context"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

var _ = poolfactory.RegisterFactoryC(DexType, NewPoolFactory)

// PoolFactory routes the core contract's logs to the markets' pools. The lister discovers the markets.
type PoolFactory struct {
	config *Config
}

func NewPoolFactory(config *Config) *PoolFactory {
	return &PoolFactory{config: config}
}

func (f *PoolFactory) DecodePoolCreated(types.Log) (*entity.Pool, error) { return nil, nil }

func (f *PoolFactory) IsEventSupported(common.Hash) bool { return false }

func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, log types.Log) ([]string, error) {
	if log.Address != common.HexToAddress(f.config.Core) {
		return nil, nil
	}
	events, err := decodeLog(log)
	if err != nil {
		return nil, err
	}
	var addresses []string
	for _, ev := range events {
		if address := poolAddress(f.config.Core, ev.marketID); !slices.Contains(addresses, address) {
			addresses = append(addresses, address)
		}
	}
	return addresses, nil
}
