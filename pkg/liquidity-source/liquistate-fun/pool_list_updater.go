package liquistatefun

import (
	"context"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

var _ = poollist.RegisterFactoryCE1(DexType, NewPoolsListUpdater)

// PoolsListUpdater walks factory.allCoins from a saved offset. It complements the CoinCreated
// decoder as a bootstrap that needs no block scan: allCoins is append-only, so the offset is a
// stable cursor. It reads only what it needs to key and filter a pool (curveOf and quoteType).
type PoolsListUpdater struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

func NewPoolsListUpdater(cfg *Config, ethrpcClient *ethrpc.Client) (*PoolsListUpdater, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolsListUpdater{config: cfg, ethrpcClient: ethrpcClient}, nil
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	var metadata ListerMetadata
	if len(metadataBytes) != 0 {
		if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
			return nil, metadataBytes, err
		}
	}
	limit := u.config.NewPoolLimit
	if limit <= 0 {
		limit = defaultNewPoolLimit
	}

	var length *big.Int
	if _, err := u.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{ABI: factoryABI,
		Target: u.config.Factory, Method: factoryMethodAllCoinsLength}, []any{&length}).Call(); err != nil {
		return nil, metadataBytes, err
	}
	total := int(length.Int64())
	if metadata.Offset >= total {
		return nil, metadataBytes, nil
	}
	end := min(total, metadata.Offset+limit)
	n := end - metadata.Offset

	coins := make([]common.Address, n)
	req := u.ethrpcClient.NewRequest().SetContext(ctx)
	for i := range n {
		req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: u.config.Factory, Method: factoryMethodAllCoins,
			Params: []any{big.NewInt(int64(metadata.Offset + i))}}, []any{&coins[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, metadataBytes, err
	}

	curves := make([]common.Address, n)
	req = u.ethrpcClient.NewRequest().SetContext(ctx)
	for i := range n {
		req.AddCall(&ethrpc.Call{ABI: factoryABI, Target: u.config.Factory, Method: factoryMethodCurveOf,
			Params: []any{coins[i]}}, []any{&curves[i]})
	}
	if _, err := req.Aggregate(); err != nil {
		return nil, metadataBytes, err
	}

	quoteTypes := make([]uint8, n)
	req = u.ethrpcClient.NewRequest().SetContext(ctx)
	for i := range n {
		req.AddCall(&ethrpc.Call{ABI: CurveABI, Target: curves[i].Hex(), Method: curveMethodQuoteType},
			[]any{&quoteTypes[i]})
	}
	resp, err := req.Aggregate()
	if err != nil {
		return nil, metadataBytes, err
	}

	pools := make([]entity.Pool, 0, n)
	for i := range n {
		if quoteTypes[i] != quoteTypeETH {
			continue
		}
		var block uint64
		if resp.BlockNumber != nil {
			block = resp.BlockNumber.Uint64()
		}
		pools = append(pools, *newPool(u.config, curves[i], coins[i], block))
	}
	logger.Infof("%s: listed %d curve(s) from allCoins[%d:%d]", DexType, len(pools), metadata.Offset, end)

	newMetadataBytes, err := json.Marshal(ListerMetadata{Offset: end})
	if err != nil {
		return nil, metadataBytes, err
	}
	return pools, newMetadataBytes, nil
}
