package firstintentprop

import (
	"context"
	"fmt"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolsListUpdater struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

// Metadata is the pairs listed at the last discovery: the price source gives them in no set order.
type Metadata struct {
	Known []string `json:"known"`
}

type rpcPair struct {
	Token0, Token1, Vault, RouterRegistry common.Address
	RouterFeature, LotSize                *big.Int
}

var _ = poollist.RegisterFactoryCE1(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolsListUpdater, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolsListUpdater{config: cfg, ethrpcClient: ethrpcClient}, nil
}

// GetNewPools returns the pairs the price source lists that it did not list at the last discovery.
func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	var metadata Metadata
	if len(metadataBytes) != 0 {
		if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
			return nil, metadataBytes, err
		}
	}
	known := make(map[string]struct{}, len(metadata.Known))
	for _, address := range metadata.Known {
		known[address] = struct{}{}
	}

	var pairs []common.Address
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: priceSourceABI, Target: u.config.PriceSource, Method: "pairs"}, []any{&pairs}).
		Call(); err != nil {
		return nil, metadataBytes, err
	}

	metadata.Known = make([]string, len(pairs))
	var added []string
	for i, pair := range pairs {
		metadata.Known[i] = hexutil.Encode(pair[:])
		if _, ok := known[metadata.Known[i]]; !ok {
			added = append(added, metadata.Known[i])
		}
	}
	pools, err := u.readPools(ctx, added)
	if err != nil {
		return nil, metadataBytes, err
	}
	newMetadata, err := json.Marshal(metadata)
	if err != nil {
		return nil, metadataBytes, err
	}
	return pools, newMetadata, nil
}

func (u *PoolsListUpdater) readPools(ctx context.Context, addresses []string) ([]entity.Pool, error) {
	if len(addresses) == 0 {
		return nil, nil
	}
	pairs := make([]rpcPair, len(addresses))
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	for i, address := range addresses {
		for method, out := range map[string]any{
			"token0": &pairs[i].Token0, "token1": &pairs[i].Token1, "vault": &pairs[i].Vault,
			"routerRegistry": &pairs[i].RouterRegistry, "routerFeature": &pairs[i].RouterFeature,
			"lotSize": &pairs[i].LotSize,
		} {
			req.AddCall(&ethrpc.Call{ABI: pairABI, Target: address, Method: method}, []any{out})
		}
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, err
	}

	now := time.Now().Unix()
	pools := make([]entity.Pool, len(addresses))
	for i, pair := range pairs {
		if pair.LotSize.Sign() == 0 {
			return nil, fmt.Errorf("%w: %s has no lot size", ErrInvalidPool, addresses[i])
		}
		static := StaticExtra{Vault: hexutil.Encode(pair.Vault[:]), LotSize: big256.FromBig(pair.LotSize)}
		if pair.RouterRegistry != (common.Address{}) {
			static.RouterRegistry = hexutil.Encode(pair.RouterRegistry[:])
			static.RouterFeature = uint256.MustFromBig(pair.RouterFeature)
		}
		staticExtra, err := json.Marshal(static)
		if err != nil {
			return nil, err
		}
		pools[i] = entity.Pool{
			Address:   addresses[i],
			Exchange:  u.config.DexID,
			Type:      DexType,
			Timestamp: now,
			Reserves:  entity.PoolReserves{"0", "0"},
			Tokens: []*entity.PoolToken{
				{Address: hexutil.Encode(pair.Token0[:]), Swappable: true},
				{Address: hexutil.Encode(pair.Token1[:]), Swappable: true},
			},
			Extra:       "{}",
			StaticExtra: string(staticExtra),
		}
	}
	return pools, nil
}
