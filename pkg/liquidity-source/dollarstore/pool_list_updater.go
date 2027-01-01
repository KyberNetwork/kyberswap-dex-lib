package dollarstore

import (
	"context"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	config         *Config
	ethrpcClient   *ethrpc.Client
	hasInitialized bool
}

var _ = poollist.RegisterFactoryCE(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(config *Config, ethrpcClient *ethrpc.Client) *PoolsListUpdater {
	return &PoolsListUpdater{config: config, ethrpcClient: ethrpcClient}
}

// GetNewPools emits the one DollarStore contract. The tracker keeps its token list current.
func (u *PoolsListUpdater) GetNewPools(ctx context.Context, _ []byte) ([]entity.Pool, []byte, error) {
	if u.hasInitialized {
		return nil, nil, nil
	}
	if !common.IsHexAddress(u.config.DollarStore) {
		return nil, nil, ErrInvalidState
	}
	state, err := fetchState(ctx, u.ethrpcClient, u.config.DollarStore)
	if err != nil {
		return nil, nil, err
	}
	p := entity.Pool{
		Address:   strings.ToLower(u.config.DollarStore),
		Exchange:  u.config.DexID,
		Type:      DexType,
		Timestamp: time.Now().Unix(),
	}
	if err := state.apply(&p); err != nil {
		return nil, nil, err
	}
	u.hasInitialized = true
	return []entity.Pool{p}, nil, nil
}
