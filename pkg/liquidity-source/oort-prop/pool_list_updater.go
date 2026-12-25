package oortprop

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

var _ = poollist.RegisterFactoryCE1(DexType, NewPoolsListUpdater)

type PoolsListUpdater struct {
	client *rpc.Client
	dexID  string
	pairs  []common.Address
}

func NewPoolsListUpdater(cfg *Config, c *ethrpc.Client) (*PoolsListUpdater, error) {
	if cfg == nil || len(cfg.Pools) == 0 || c == nil {
		return nil, fmt.Errorf("oort: missing pools or RPC client")
	}
	seen := map[common.Address]bool{}
	l := &PoolsListUpdater{client: c.GetETHClient().Client(), dexID: cfg.DexID}
	for _, raw := range cfg.Pools {
		a := common.HexToAddress(raw)
		if !common.IsHexAddress(raw) || a == (common.Address{}) || seen[a] {
			return nil, fmt.Errorf("oort: invalid or duplicate pool %q", raw)
		}
		seen[a] = true
		l.pairs = append(l.pairs, a)
	}
	return l, nil
}

func (l *PoolsListUpdater) GetNewPools(ctx context.Context, metadata []byte) ([]entity.Pool, []byte, error) {
	// Remember addresses, so reordering the configured diamonds is harmless.
	var seen map[common.Address]bool
	if len(metadata) > 0 {
		if err := json.Unmarshal(metadata, &seen); err != nil {
			return nil, metadata, err
		}
	}
	if seen == nil {
		seen = make(map[common.Address]bool)
	}
	var pools []entity.Pool
	var r *pinnedReader
	for _, pair := range l.pairs {
		if seen[pair] {
			continue
		}
		if r == nil {
			var err error
			r, err = pin(ctx, l.client, 0)
			if err != nil {
				return nil, metadata, err
			}
		}
		out, err := r.batch(ctx, pair, &pairABI, []getter{{"token0", nil}, {"token1", nil}})
		if err != nil {
			return nil, metadata, err
		}
		a, b := out[0].address(0), out[1].address(0)
		if a == (common.Address{}) || b == (common.Address{}) || a == b {
			return nil, metadata, fmt.Errorf("oort: invalid tokens for %s", pair)
		}
		pools = append(pools, entity.Pool{
			Address: hexutil.Encode(pair[:]), Type: DexType, Exchange: l.dexID,
			Timestamp: int64(r.Timestamp),
			Tokens:    []*entity.PoolToken{{Address: hexutil.Encode(a[:]), Swappable: true}, {Address: hexutil.Encode(b[:]), Swappable: true}},
			Reserves:  entity.PoolReserves{"0", "0"},
		})
		seen[pair] = true
	}
	next, err := json.Marshal(seen)
	return pools, next, err
}
