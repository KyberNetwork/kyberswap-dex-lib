package kalos

import (
	"context"

	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ = poolfactory.RegisterStaticFactory(&PoolFactory{}, HookAddresses...)

type PoolFactory struct {
	pool.FactoryDecoder
}

// DecodePoolAddressesFromFactoryLog maps the hook's owner events that change a pool's tracked state to the pool.
// FeaturesSet carries no pool id; NextTrackAt covers it.
func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, log ethtypes.Log) ([]string, error) {
	if len(log.Topics) < 2 || valueobject.IsZeroAddress(log.Address) {
		return nil, nil
	}

	for _, name := range trackedEvents {
		if log.Topics[0] == kalosDynamicABI.Events[name].ID {
			return []string{hexutil.Encode(log.Topics[1][:])}, nil
		}
	}
	return nil, nil
}
