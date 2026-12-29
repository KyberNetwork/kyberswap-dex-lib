package quartzbackstop

import (
	"context"
	"fmt"
	"slices"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

// PoolsListUpdater lists one pool per vault of the registry: Tokens are [SHARE(), asset()].
type PoolsListUpdater struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

// Metadata lists the vaults already emitted. The registry is immutable, so the list only grows
// until every queue is seen.
type Metadata struct {
	Seen map[string]bool `json:"seen"`
}

var _ = poollist.RegisterFactoryCE1(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolsListUpdater, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolsListUpdater{config: cfg, ethrpcClient: ethrpcClient}, nil
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	var metadata Metadata
	if len(metadataBytes) != 0 {
		if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
			return nil, metadataBytes, err
		}
	}
	if metadata.Seen == nil {
		metadata.Seen = make(map[string]bool)
	}

	// vaultOf(which) reverts with UnknownQueue past the last queue.
	var vaults [maxQueues]common.Address
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	for which := range maxQueues {
		req.AddCall(&ethrpc.Call{ABI: registryABI, Target: u.config.Registry, Method: "vaultOf",
			Params: []any{uint8(which)}}, []any{&vaults[which]})
	}
	resp, err := req.TryAggregate()
	if err != nil {
		return nil, metadataBytes, err
	}
	var fresh []string
	for which, ok := range resp.Result {
		if !ok || vaults[which] == (common.Address{}) {
			continue
		}
		if address := hexutil.Encode(vaults[which][:]); !metadata.Seen[address] && !slices.Contains(fresh, address) {
			fresh = append(fresh, address)
		}
	}
	if len(fresh) == 0 {
		return nil, metadataBytes, nil
	}

	infos := make([]vaultInfo, len(fresh))
	req = u.ethrpcClient.NewRequest().SetContext(ctx)
	for i, vault := range fresh {
		req.AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "SHARE"}, []any{&infos[i].Share}).
			AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "asset"}, []any{&infos[i].Asset}).
			AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "KIND"}, []any{&infos[i].Kind}).
			AddCall(&ethrpc.Call{ABI: vaultABI, Target: vault, Method: "MIN_FACE"}, []any{&infos[i].MinFace})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, metadataBytes, err
	}

	pools := make([]entity.Pool, 0, len(fresh))
	for i, vault := range fresh {
		pool, err := newPool(u.config.DexID, vault, infos[i])
		if err != nil {
			return nil, metadataBytes, err
		}
		pools = append(pools, pool)
		metadata.Seen[vault] = true
	}
	newMetadata, err := json.Marshal(metadata)
	if err != nil {
		return nil, metadataBytes, err
	}
	return pools, newMetadata, nil
}

func newPool(dexID, vault string, info vaultInfo) (entity.Pool, error) {
	minFace := word(&info.MinFace)
	if minFace.IsZero() || (info.Kind != kindCooldown && info.Kind != kindAxis) {
		return entity.Pool{}, fmt.Errorf("%w: vault %s kind %d", ErrInvalidPool, vault, info.Kind)
	}
	staticExtra, err := json.Marshal(StaticExtra{Kind: info.Kind, MinFace: minFace})
	if err != nil {
		return entity.Pool{}, err
	}
	return entity.Pool{
		Address:  vault,
		Exchange: dexID,
		Type:     DexType,
		Reserves: entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{Address: hexutil.Encode(info.Share[:]), Swappable: true},
			{Address: hexutil.Encode(info.Asset[:]), Swappable: true},
		},
		Extra:       "{}",
		StaticExtra: string(staticExtra),
	}, nil
}
