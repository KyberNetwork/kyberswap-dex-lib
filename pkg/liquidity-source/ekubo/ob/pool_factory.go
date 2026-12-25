package ekuboob

import (
	"context"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/poolfactory"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	_ = poolfactory.RegisterFactory(DexType, NewPoolFactory)

	_ pool.IPoolFactoryDecoder = (*PoolFactory)(nil)
	_ pool.IPoolDecoder        = (*PoolFactory)(nil)
)

// PoolFactory discovers Ekubo LimitOrders books from SetBatch LOG0 events (both live and via
// poolfactory.FilterLogsBackfiller) and routes both SetBatch and Take LOG0 events to their book's
// pool address for event-driven PoolTracker refreshes.
type PoolFactory struct {
	cfg         *Config
	limitOrders common.Address
}

func NewPoolFactory(params poolfactory.PoolsDecoderParams[Config]) (*PoolFactory, error) {
	cfg := params.Cfg
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &PoolFactory{
		cfg:         cfg,
		limitOrders: common.HexToAddress(cfg.LimitOrders),
	}, nil
}

// IsEventSupported opts into topicless (LOG0) logs, whose topic0 is common.Hash{}.
func (f *PoolFactory) IsEventSupported(topic common.Hash) bool {
	return topic == (common.Hash{})
}

// DecodePoolCreated builds a newly discovered book entity.Pool from any SetBatch log that places
// resting liquidity. Decoding is pure and deterministic; repeated placements in the same book produce
// the same pool Address and are deduplicated downstream.
func (f *PoolFactory) DecodePoolCreated(event types.Log) (*entity.Pool, error) {
	if event.Removed || event.Address != f.limitOrders || len(event.Topics) != 0 {
		return nil, nil
	}
	parsed, err := ParseLimitOrdersLog(event.Data)
	if err != nil {
		return nil, err
	}
	if parsed.Kind != LogKindSetBatch || !parsed.SetBatch.HasPlaced || sameGraphToken(parsed.Token0, parsed.Token1, f.cfg.ChainID) {
		return nil, nil
	}
	return buildBookEntityPool(f.cfg, f.limitOrders, parsed.Token0, parsed.Token1, time.Now().Unix())
}

// Decode implements pool.IPoolDecoder, grouping LimitOrders logs by affected book pool address.
func (f *PoolFactory) Decode(ctx context.Context, logs []types.Log) (map[string][]types.Log, error) {
	addressLogs := make(map[string][]types.Log)
	for _, lg := range logs {
		addrs, err := f.DecodePoolAddressesFromFactoryLog(ctx, lg)
		if err != nil {
			return nil, err
		}
		for _, addr := range addrs {
			addressLogs[addr] = append(addressLogs[addr], lg)
		}
	}
	return addressLogs, nil
}

// DecodePoolAddressesFromFactoryLog routes any SetBatch or Take LOG0 event emitted by LimitOrders
// to the corresponding book pool address so pool-service triggers an immediate tracker update.
func (f *PoolFactory) DecodePoolAddressesFromFactoryLog(_ context.Context, lg types.Log) ([]string, error) {
	if lg.Address != f.limitOrders || len(lg.Topics) != 0 {
		return nil, nil
	}
	parsed, err := ParseLimitOrdersLog(lg.Data)
	if err != nil {
		return nil, err
	}
	return []string{BookPoolAddress(f.limitOrders, parsed.Token0, parsed.Token1)}, nil
}

func buildBookEntityPool(
	cfg *Config,
	limitOrders, token0, token1 common.Address,
	nowUnix int64,
) (*entity.Pool, error) {
	raw0 := hexutil.Encode(token0[:])
	raw1 := hexutil.Encode(token1[:])

	staticExtraBytes, err := json.Marshal(StaticExtra{
		Core:        cfg.Core,
		LimitOrders: cfg.LimitOrders,
		DataFetcher: cfg.DataFetcher,
		Router:      cfg.Router,
		Token0:      raw0,
		Token1:      raw1,
		MaxAgeSec:   cfg.MaxAgeSec,
	})
	if err != nil {
		return nil, err
	}

	return &entity.Pool{
		Address:   BookPoolAddress(limitOrders, token0, token1),
		Exchange:  cfg.DexID,
		Type:      DexType,
		Timestamp: nowUnix,
		Reserves:  entity.PoolReserves{"0", "0"},
		Tokens: []*entity.PoolToken{
			{
				Address:   valueobject.ZeroToWrappedLower(raw0, cfg.ChainID),
				Swappable: true,
			},
			{
				Address:   valueobject.ZeroToWrappedLower(raw1, cfg.ChainID),
				Swappable: true,
			},
		},
		Extra:       "{}",
		StaticExtra: string(staticExtraBytes),
	}, nil
}
