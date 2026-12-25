package ekuboob

import (
	"context"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

var _ = poollist.RegisterFactory(DexType, NewPoolsListUpdater)

// PoolsListUpdater seeds any operator-configured Config.Pairs incrementally without performing
// FilterLogs scans (historical and live event discovery run via PoolFactory and FilterLogsBackfiller).
type PoolsListUpdater struct {
	cfg         *Config
	limitOrders common.Address
}

type poolsListMetadata struct {
	Seeded []string `json:"seeded,omitempty"`
}

func NewPoolsListUpdater(params poollist.PoolsListerParams[Config]) (*PoolsListUpdater, error) {
	cfg := params.Cfg
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolsListUpdater{
		cfg:         cfg,
		limitOrders: common.HexToAddress(cfg.LimitOrders),
	}, nil
}

func (u *PoolsListUpdater) GetNewPools(_ context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	if len(u.cfg.Pairs) == 0 {
		return nil, metadataBytes, nil
	}

	var meta poolsListMetadata
	if len(metadataBytes) > 0 {
		if err := json.Unmarshal(metadataBytes, &meta); err != nil {
			return nil, metadataBytes, err
		}
	}

	seen := make(map[string]struct{}, len(meta.Seeded)+len(u.cfg.Pairs))
	for _, addr := range meta.Seeded {
		seen[addr] = struct{}{}
	}

	now := time.Now().Unix()
	var newPools []entity.Pool
	seeded := slices.Clone(meta.Seeded)

	for _, pair := range u.cfg.Pairs {
		token0, token1, err := normalizeBookPair(pair.TokenA, pair.TokenB)
		if err != nil {
			return nil, metadataBytes, err
		}
		poolAddr := BookPoolAddress(u.limitOrders, token0, token1)
		if _, ok := seen[poolAddr]; ok {
			continue
		}
		seen[poolAddr] = struct{}{}
		seeded = append(seeded, poolAddr)

		p, err := buildBookEntityPool(u.cfg, u.limitOrders, token0, token1, now)
		if err != nil {
			return nil, metadataBytes, err
		}
		newPools = append(newPools, *p)
	}

	if len(newPools) == 0 {
		return nil, metadataBytes, nil
	}

	newMetaBytes, err := json.Marshal(poolsListMetadata{Seeded: seeded})
	if err != nil {
		return nil, metadataBytes, err
	}
	return newPools, newMetaBytes, nil
}
