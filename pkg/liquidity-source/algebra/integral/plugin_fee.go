package integral

import (
	"context"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/algebra/integral/nami"
)

// hasUnknownFeeModel tells whether a pool's DYNAMIC_FEE plugin sets its fee through none of the models the
// tracker reads: the dynamic fee config, the sliding fee factors and Nami. A sliding fee whose read failed
// has no factors and counts as absent. Only the pool itself, through fee(), knows such a plugin's fee.
func hasUnknownFeeModel(pluginConfig uint8, dynamicFee *DynamicFeeConfig, slidingFee *SlidingFeeConfig,
	namiFee *nami.Config) bool {
	return pluginConfig&DYNAMIC_FEE_FLAG != 0 && dynamicFee == nil && namiFee == nil &&
		(slidingFee == nil || slidingFee.ZeroToOneFeeFactor == nil)
}

func (p *PoolSimulator) hasUnknownFeeModel() bool {
	return hasUnknownFeeModel(p.globalState.PluginConfig, p.dynamicFee, p.slidingFee, p.namiFee)
}

// beforeSwapUnknown prices a swap with the fee the pool reported through fee(). Without it the pool's
// fee is not known, and lastFee is not it.
func (p *PoolSimulator) beforeSwapUnknown(v *quoteView) error {
	if p.pluginFee == nil {
		return ErrUnknownPluginFee
	}
	v.lastFee = *p.pluginFee
	return nil
}

// readPluginFee reads pool.fee() at block, where the core asks the plugin for its current fee. A plugin
// that cannot tell it without extra data makes the call revert, which is no error: it returns nil.
func (d *PoolTracker) readPluginFee(ctx context.Context, pool string, block *big.Int,
	overrides map[common.Address]gethclient.OverrideAccount) (*uint16, error) {
	var fee uint16
	resp, err := d.EthrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(block).SetOverrides(overrides).
		AddCall(&ethrpc.Call{ABI: poolV12ABI, Target: pool, Method: poolFeeMethod}, []any{&fee}).TryAggregate()
	if err != nil {
		return nil, err
	}
	if !resp.Result[0] {
		logger.WithFields(logger.Fields{"poolAddress": pool, "dexID": d.config.DexID}).
			Warn("fee() of the pool reverted, its dynamic fee plugin is unknown")
		return nil, nil
	}
	return &fee, nil
}
