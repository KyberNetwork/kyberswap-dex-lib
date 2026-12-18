package boltprop

import (
	"context"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	cfg          *Config
	ethrpcClient *ethrpc.Client
}

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) *PoolsListUpdater {
	return &PoolsListUpdater{cfg: cfg, ethrpcClient: ethrpcClient}
}

// GetNewPools lists one route per (pool, quote token) from the pools in SwapFees.getAllPoolFeeConfigs(), the pool's
// getConfig().baseToken and getQuoteTokens(). Routes are not probed: an inactive route
// (PriceNotFound/ExposureNotFound) or an expired price (PriceStale) just yields an empty
// ladder in the tracker, and probing here would hide a route that hit a stale quote at
// listing time. The full list is returned on every poll; the caller skips known pools.
func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	if u.cfg.SwapFees == "" {
		return nil, metadataBytes, nil
	}

	var feeConfigs []poolQuote
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).
		AddCall(&ethrpc.Call{ABI: boltABI, Target: u.cfg.SwapFees, Method: "getAllPoolFeeConfigs"}, []any{&feeConfigs}).
		Aggregate(); err != nil {
		return nil, metadataBytes, err
	}
	// SwapFees no longer has getPools(): collect the distinct pools that have a fee config.
	var pools []common.Address
	seen := make(map[common.Address]struct{}, len(feeConfigs))
	for _, fc := range feeConfigs {
		if _, ok := seen[fc.Pool]; !ok {
			seen[fc.Pool] = struct{}{}
			pools = append(pools, fc.Pool)
		}
	}

	configs := make([]poolConfig, len(pools))
	quotes := make([][]common.Address, len(pools))
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	for i, p := range pools {
		req.AddCall(&ethrpc.Call{ABI: boltABI, Target: p.Hex(), Method: "getConfig"}, []any{&configs[i]}).
			AddCall(&ethrpc.Call{ABI: boltABI, Target: p.Hex(), Method: "getQuoteTokens"}, []any{&quotes[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, metadataBytes, err
	}

	out, err := buildPools(u.cfg.DexID, pools, configs, quotes, time.Now().Unix())
	return out, metadataBytes, err
}

func buildPools(dexID string, pools []common.Address, configs []poolConfig, quotes [][]common.Address,
	now int64) ([]entity.Pool, error) {
	var out []entity.Pool
	for i, p := range pools {
		poolAddr := hexutil.Encode(p[:])
		staticExtra, err := json.Marshal(StaticExtra{Pool: poolAddr})
		if err != nil {
			return nil, err
		}
		base := hexutil.Encode(configs[i].BaseToken[:])
		for _, q := range quotes[i] {
			quote := hexutil.Encode(q[:])
			if quote == base {
				continue
			}
			out = append(out, entity.Pool{
				Address:   strings.ToLower(dexID) + "_" + poolAddr + "_" + quote,
				Exchange:  dexID,
				Type:      DexType,
				Timestamp: now,
				Reserves:  entity.PoolReserves{"0", "0"},
				Tokens: []*entity.PoolToken{
					{Address: quote, Swappable: true},
					{Address: base, Swappable: true},
				},
				Extra:       "{}",
				StaticExtra: string(staticExtra),
			})
		}
	}
	return out, nil
}
