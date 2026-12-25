package spirehypercoreprop

import (
	"context"
	"fmt"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

type PoolsListUpdater struct {
	config *Config
	client *ethrpc.Client
}

func NewPoolsListUpdater(config *Config, client *ethrpc.Client) *PoolsListUpdater {
	return &PoolsListUpdater{config: config, client: client}
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadata []byte) ([]entity.Pool, []byte, error) {
	seen := map[string]bool{}
	if len(metadata) != 0 {
		if err := json.Unmarshal(metadata, &seen); err != nil {
			return nil, metadata, err
		}
		if seen == nil {
			seen = map[string]bool{}
		}
	}

	addresses := make([]string, 0, len(u.config.Pools))
	queued := map[string]bool{}
	for _, raw := range u.config.Pools {
		if !common.IsHexAddress(raw) {
			return nil, metadata, fmt.Errorf("invalid spire-hypercore-prop pool: %s", raw)
		}
		addr := common.HexToAddress(raw)
		if addr == (common.Address{}) {
			return nil, metadata, ErrInvalidState
		}
		key := hexutil.Encode(addr[:])
		if !seen[key] && !queued[key] {
			addresses = append(addresses, key)
			queued[key] = true
		}
	}
	if len(addresses) == 0 {
		return nil, metadata, nil
	}

	tokens := make([][2]common.Address, len(addresses))
	pxDens := make([]*uint256.Int, len(addresses))
	spotIndexes := make([]uint32, len(addresses))
	req := u.client.R().SetContext(ctx)
	for i, address := range addresses {
		req.AddCall(&ethrpc.Call{ABI: poolABI, Target: address, Method: "token0"}, []any{&tokens[i][0]})
		req.AddCall(&ethrpc.Call{ABI: poolABI, Target: address, Method: "token1"}, []any{&tokens[i][1]})
		req.AddCall(&ethrpc.Call{ABI: poolABI, Target: address, Method: "pxDen"}, []any{&pxDens[i]})
		req.AddCall(&ethrpc.Call{ABI: poolABI, Target: address, Method: "spotIndex"}, []any{&spotIndexes[i]})
	}
	resp, err := req.TryAggregate()
	if err != nil {
		return nil, metadata, err
	}
	if len(resp.Result) != len(addresses)*4 {
		return nil, metadata, ErrInvalidState
	}

	var pools []entity.Pool
	for i, address := range addresses {
		if !resp.Result[4*i] || !resp.Result[4*i+1] || !resp.Result[4*i+2] || !resp.Result[4*i+3] {
			continue
		}
		pair := tokens[i]
		if pair[0] == (common.Address{}) || pair[1] == (common.Address{}) || pair[0] == pair[1] ||
			pxDens[i] == nil || pxDens[i].IsZero() {
			continue
		}
		staticExtra, err := json.Marshal(StaticExtra{PxDen: pxDens[i].Dec(), SpotIndex: spotIndexes[i]})
		if err != nil {
			return nil, metadata, err
		}
		pools = append(pools, entity.Pool{
			Address:     address,
			Exchange:    u.config.DexID,
			Type:        DexType,
			Timestamp:   time.Now().Unix(),
			Reserves:    entity.PoolReserves{"0", "0"},
			StaticExtra: string(staticExtra),
			Extra:       "{}",
			Tokens: []*entity.PoolToken{
				{Address: hexutil.Encode(pair[0][:]), Swappable: true},
				{Address: hexutil.Encode(pair[1][:]), Swappable: true},
			},
		})
		seen[address] = true
	}

	next, err := json.Marshal(seen)
	return pools, next, err
}
