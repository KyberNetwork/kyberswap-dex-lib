package lazy

import (
	"github.com/KyberNetwork/ethrpc"

	dexT1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-t1"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

// PoolTracker is the dex-t1 tracker plus the batched (lazy) refresh in pool_tracker_lazy.go.
type PoolTracker struct {
	*dexT1.PoolTracker
	config       *dexT1.Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE0(dexT1.DexType, NewPoolTracker)

func NewPoolTracker(config *dexT1.Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		PoolTracker:  dexT1.NewPoolTracker(config, ethrpcClient),
		config:       config,
		ethrpcClient: ethrpcClient,
	}
}
