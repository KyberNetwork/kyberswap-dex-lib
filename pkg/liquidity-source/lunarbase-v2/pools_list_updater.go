package lunarbasev2

import (
	"context"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	poollist "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/list"
)

type PoolsListUpdater struct {
	tracker     *PoolTracker
	initialized bool
}

var _ = poollist.RegisterFactoryCE1(DexType, NewPoolsListUpdater)

func NewPoolsListUpdater(config *Config, client *ethrpc.Client) (*PoolsListUpdater, error) {
	t, err := NewPoolTracker(config, client)
	if err != nil {
		return nil, err
	}
	return &PoolsListUpdater{tracker: t}, nil
}

func (u *PoolsListUpdater) GetNewPools(ctx context.Context, metadata []byte) ([]entity.Pool, []byte, error) {
	if u.initialized {
		return nil, metadata, nil
	}
	result, err := u.discover(ctx)
	if err != nil {
		return nil, metadata, err
	}
	u.initialized = true
	return result, metadata, nil
}

// Discovery validates the registry without fetching mutable pool balances.
func (u *PoolsListUpdater) discover(ctx context.Context) (pools []entity.Pool, err error) {
	defer catchDomain(&err)
	t := u.tracker
	cfg := &t.config
	h, err := t.latest(ctx, 0)
	if err != nil {
		return nil, err
	}
	b := batch{core: cfg.Core, block: rpc.BlockNumberOrHashWithHash(h.Hash, true)}
	version := b.call("laneStorageVersion()")
	cash := b.call("cash()")
	ids := make([]*string, len(cfg.Lanes))
	for i, l := range cfg.Lanes {
		ids[i] = b.call("laneId(address)", l.Asset)
	}
	if err = b.run(ctx, t.client); err != nil {
		return nil, err
	}
	if decode(version, 1).u(0, 64) != 5 || decode(cash, 1)[0].Bytes32() != common.HexToHash(cfg.Cash) {
		return nil, errInvalidPool
	}
	result := make([]entity.Pool, len(cfg.Lanes))
	for i, l := range cfg.Lanes {
		if decode(ids[i], 1).u(0, 64) != l.ID {
			return nil, errInvalidPool
		}
		result[i], err = newEntity(cfg.DexID, cfg.market(l))
		if err != nil {
			return nil, err
		}
	}
	if err = t.verify(ctx, h); err != nil {
		return nil, err
	}
	return result, nil
}
