package erc4626

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// poolsListBatchSize caps how many vaults one GetNewPools call lists: listing the whole config at
// once times out on ethereum.
const poolsListBatchSize = 20

type PoolsListUpdater struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client

	logger logger.Logger

	// offset is how far the one-time vault walk got. It is in memory only, never in metadata, so
	// every restart walks from 0 and picks up vaults added to the config.
	offset int
}

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) *PoolsListUpdater {
	lg := logger.WithFields(logger.Fields{
		"dexId":   cfg.DexId,
		"dexType": DexType,
	})

	return &PoolsListUpdater{
		cfg:          cfg,
		ethrpcClient: ethrpcClient,
		logger:       lg,
	}
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	u.logger.Infof("Start updating pools list.")
	defer func() {
		u.logger.Infof("Finish updating pools list.")
	}()

	// sorted so the offset means the same vault across batches (map order is random)
	vaultAddrs := slices.Sorted(maps.Keys(u.cfg.Vaults))
	if u.offset >= len(vaultAddrs) {
		// the walk is done; later calls do no RPC
		return nil, metadataBytes, nil
	}

	end := min(u.offset+poolsListBatchSize, len(vaultAddrs))

	pools := make([]entity.Pool, 0, end-u.offset)
	failed := 0
	for _, vaultAddr := range vaultAddrs[u.offset:end] {
		pool, err := u.getNewPool(ctx, vaultAddr, u.cfg.Vaults[vaultAddr])
		if err != nil {
			// skip and keep the walk moving: one vault that never lists must not block the rest
			failed++
			u.logger.WithFields(logger.Fields{
				"vault": vaultAddr,
				"error": err,
			}).Warn("skipping vault")
			continue
		}
		pools = append(pools, *pool)
	}

	u.offset = end

	u.logger.WithFields(logger.Fields{
		"offset":    end,
		"total":     len(vaultAddrs),
		"new_pools": len(pools),
		"failed":    failed,
	}).Infof("Listed vault batch.")

	return pools, metadataBytes, nil
}

func (u *PoolsListUpdater) getNewPool(ctx context.Context, vaultAddr string, vaultCfg VaultCfg) (*entity.Pool, error) {
	assetToken, state, err := FetchAssetAndState(ctx, u.ethrpcClient, vaultAddr, vaultCfg, true, nil)
	if err != nil {
		return nil, err
	}

	staticExtraBytes, err := json.Marshal(StaticExtra{
		IsNativeAsset: valueobject.IsNative(hexutil.Encode(assetToken[:])),
	})
	if err != nil {
		return nil, err
	}

	p := &entity.Pool{
		Address:  strings.ToLower(vaultAddr),
		Exchange: u.cfg.DexId,
		Type:     DexType,
		Tokens: []*entity.PoolToken{
			{Address: strings.ToLower(vaultAddr), Swappable: true},
			{Address: valueobject.WrapNativeLower(hexutil.Encode(assetToken[:]), u.cfg.ChainId), Swappable: true},
		},
		StaticExtra: string(staticExtraBytes),
	}

	return p, UpdateEntityState(p, vaultCfg, state)
}
