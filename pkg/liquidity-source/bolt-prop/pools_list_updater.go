package boltprop

import (
	"context"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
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

// GetNewPools lists one entity per token pair from the pools in SwapFees.getAllPoolFeeConfigs(), the pool's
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

// buildPools makes one entity per token pair, tokens sorted by address. Two routes over a pair in
// opposite directions share the entity; the id holds only the tokens, so it survives a later second route.
func buildPools(dexID string, pools []common.Address, configs []poolConfig, quotes [][]common.Address,
	now int64) ([]entity.Pool, error) {
	var out []entity.Pool
	var statics []StaticExtra
	byID := make(map[string]int)
	for i, p := range pools {
		poolAddr := hexutil.Encode(p[:])
		base := hexutil.Encode(configs[i].BaseToken[:])
		for _, q := range quotes[i] {
			quote := hexutil.Encode(q[:])
			if quote == base {
				continue
			}
			tokens, dir := [2]string{quote, base}, 0
			if base < quote {
				tokens, dir = [2]string{base, quote}, 1
			}
			id := strings.ToLower(dexID) + "_" + tokens[0] + "_" + tokens[1]
			j, ok := byID[id]
			if !ok {
				j = len(out)
				byID[id] = j
				statics = append(statics, StaticExtra{})
				out = append(out, entity.Pool{
					Address:   id,
					Exchange:  dexID,
					Type:      DexType,
					Timestamp: now,
					Reserves:  entity.PoolReserves{"0", "0"},
					Tokens: []*entity.PoolToken{
						{Address: tokens[0], Swappable: true},
						{Address: tokens[1], Swappable: true},
					},
					Extra: "{}",
				})
			}
			if other := statics[j].Pools[dir]; other != "" {
				logger.Warnf("%s: pool %s repeats the direction of pool %s, skipped", id, poolAddr, other)
				continue
			}
			statics[j].Pools[dir] = poolAddr
		}
	}
	for j := range out {
		staticExtra, err := json.Marshal(statics[j])
		if err != nil {
			return nil, err
		}
		out[j].StaticExtra = string(staticExtra)
	}
	return out, nil
}
