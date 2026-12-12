package euclideanhub

import (
	"context"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	config       *Config
	ethrpcClient *ethrpc.Client
	hasInit      bool
}

var _ = poollist.RegisterFactoryCE1(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(cfg *Config, client *ethrpc.Client) (*PoolsListUpdater, error) {
	if !common.IsHexAddress(cfg.HubAddress) || !common.IsHexAddress(cfg.LensAddress) {
		return nil, ErrMissingConfig
	}
	return &PoolsListUpdater{
		config:       cfg,
		ethrpcClient: client,
	}, nil
}

func (l *PoolsListUpdater) GetNewPools(ctx context.Context, metadataBytes []byte) ([]entity.Pool, []byte, error) {
	if l.hasInit || len(metadataBytes) > 0 {
		return nil, metadataBytes, nil
	}

	snap, err := fetchHubSnapshot(ctx, l.ethrpcClient, l.config.LensAddress, l.config.HubAddress, nil)
	if err != nil {
		return nil, metadataBytes, err
	}

	staticExtraBytes, err := json.Marshal(StaticExtra{
		LensAddress: strings.ToLower(l.config.LensAddress),
	})
	if err != nil {
		return nil, metadataBytes, err
	}

	tokens, reserves, extra := convertSnapshot(snap)
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return nil, metadataBytes, err
	}

	p := entity.Pool{
		Address:     strings.ToLower(l.config.HubAddress),
		Exchange:    l.config.DexID,
		Type:        DexType,
		Timestamp:   time.Now().Unix(),
		BlockNumber: extra.BlockNumber,
		Reserves:    reserves,
		Tokens:      tokens,
		Extra:       string(extraBytes),
		StaticExtra: string(staticExtraBytes),
	}

	l.hasInit = true
	return []entity.Pool{p}, []byte{1}, nil
}
