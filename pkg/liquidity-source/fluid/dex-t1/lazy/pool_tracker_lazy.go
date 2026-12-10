package lazy

import (
	"context"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	dexT1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-t1"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var _ poolpkg.IBatchRPCPoolTracker = (*PoolTracker)(nil)

func (t *PoolTracker) LazyNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params poolpkg.GetNewPoolStateParams,
) (poolpkg.ILazyRequest, func(*big.Int) (entity.Pool, error), error) {
	return t.lazyNewPoolState(ctx, p, params, nil)
}

func (t *PoolTracker) LazyNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params poolpkg.GetNewPoolStateWithOverridesParams,
) (poolpkg.ILazyRequest, func(*big.Int) (entity.Pool, error), error) {
	return t.lazyNewPoolState(ctx, p, poolpkg.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (t *PoolTracker) lazyNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ poolpkg.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (poolpkg.ILazyRequest, func(*big.Int) (entity.Pool, error), error) {
	req, applyResult := t.lazycall(ctx, &p, overrides)
	return req, applyResult, nil
}

func (t *PoolTracker) lazycall(
	ctx context.Context,
	p *entity.Pool,
	overrides map[common.Address]gethclient.OverrideAccount,
) (poolpkg.ILazyRequest, func(*big.Int) (entity.Pool, error)) {
	d := newRPCData()
	constants := poolConstants(*p)

	r := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides)
	req := poolpkg.LazyRequest{Request: r}
	addRPCCalls(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) }, p.Address, t.config.DexReservesResolver, d, constants)

	return &req, func(blockNumber *big.Int) (entity.Pool, error) {
		if constants == nil {
			constants = d.constantsReader.PoolConstants()
			req2 := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides).SetBlockNumber(blockNumber)
			d.fetch.AddCalls(func(c *ethrpc.Call, o []any) { req2.AddCall(c, o) }, p.Address, t.config.DexReservesResolver, constants)
			if _, err := req2.Aggregate(); err != nil {
				return *p, err
			}
		}
		var err error
		p.StaticExtra, err = dexT1.PersistConstants(p.StaticExtra, t.config.DexReservesResolver, constants)
		if err != nil {
			return *p, err
		}
		d.chainState, err = d.fetch.Build(d.dexVariables2)
		if err != nil {
			return *p, err
		}
		if !d.chainState.OldModule {
			d.chainState.StorageUpdateThreshold, err = dexT1.StorageUpdateThreshold(ctx, t.ethrpcClient, constants.Liquidity)
			if err != nil {
				return *p, err
			}
		}
		return buildPoolState(*p, d, blockNumber)
	}
}
