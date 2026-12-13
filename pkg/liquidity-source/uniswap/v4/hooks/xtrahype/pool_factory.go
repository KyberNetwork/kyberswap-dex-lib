package xtrahype

import (
	"context"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
)

var _ = poolfactory.RegisterStaticFactory(&PoolFactory{}, append(slices.Clone(HookAddresses), lo.Keys(ReferencePools)...)...)

type PoolFactory struct {
	pool.FactoryDecoder
}

// DecodePoolAddressesFromFactoryLog maps the logs that change a pool's quote to the pool: the hook's PoolConfigured
// (new settings) and the reference's Recorded (a new price).
func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, log ethtypes.Log) ([]string, error) {
	if len(log.Topics) == 0 || !isTrackedTopic(log.Topics[0]) {
		return nil, nil
	}
	if log.Topics[0] == poolConfiguredTopic && len(log.Topics) >= 2 && slices.Contains(HookAddresses, log.Address) {
		return []string{hexutil.Encode(log.Topics[1][:])}, nil
	}
	if log.Topics[0] == recordedTopic {
		return lo.Map(ReferencePools[log.Address], func(id common.Hash, _ int) string { return hexutil.Encode(id[:]) }), nil
	}
	return nil, nil
}
