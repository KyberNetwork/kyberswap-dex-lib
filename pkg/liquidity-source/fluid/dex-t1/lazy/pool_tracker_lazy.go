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
	d := dexT1.NewRPCData()
	// A StaticExtra that does not unmarshal reads as "no cached constants"; the full refresh below reports it.
	constants, _ := dexT1.PoolConstantsOf(*p)

	r := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides)
	req := poolpkg.LazyRequest{Request: r}
	dexT1.AddRPCCalls(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) }, p.Address, t.config.DexReservesResolver, d, constants)
	unpacked := trackUnpacks(&req)

	return &req, func(blockNumber *big.Int) (entity.Pool, error) {
		if constants == nil {
			// The batch height may be an aggregate's Solidity block.number (the L1 height on
			// Arbitrum), so never pin follow-up reads to it: rerun the whole refresh at a fresh
			// RPC head instead of mixing two blocks' state.
			return t.GetNewPoolStateWithOverrides(ctx, *p, poolpkg.GetNewPoolStateWithOverridesParams{Overrides: overrides})
		}
		// The consumer dispatches each call independently and keeps going when one fails, leaving
		// that call's pre-allocated output at its zero value. Building from such a batch silently
		// corrupts the pool (or panics on a nil reserve field), so fail closed and keep last state.
		for _, ok := range unpacked {
			if !ok {
				return *p, dexT1.ErrLazyBatchIncomplete
			}
		}
		var err error
		p.StaticExtra, err = dexT1.PersistConstants(p.StaticExtra, t.config.DexReservesResolver, constants)
		if err != nil {
			return *p, err
		}
		d.ChainState, err = d.Fetch.Build(d.DexVariables2)
		if err != nil {
			return *p, err
		}
		d.ChainState.StorageUpdateThreshold, d.ChainState.OldModule, err = dexT1.DetectModule(ctx, t.ethrpcClient, constants.Liquidity, blockNumber)
		if err != nil {
			return *p, err
		}
		return dexT1.BuildPoolState(*p, d, blockNumber)
	}
}

// trackUnpacks wraps each batch unpack so a successful decode marks its call delivered. The consumer
// runs these closures per call; a failed eth_call leaves the result nil and the unpack errors, so the
// flag stays false and applyResult can fail the refresh closed instead of trusting zero outputs.
func trackUnpacks(req *poolpkg.LazyRequest) []bool {
	unpacked := make([]bool, len(req.Unpacks))
	for i, unpack := range req.Unpacks {
		i, unpack := i, unpack
		req.Unpacks[i] = func(res []byte) error {
			if err := unpack(res); err != nil {
				return err
			}
			unpacked[i] = true
			return nil
		}
	}
	return unpacked
}
