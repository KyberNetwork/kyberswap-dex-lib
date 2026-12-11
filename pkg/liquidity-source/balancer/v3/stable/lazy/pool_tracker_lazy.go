package lazy

import (
	"context"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
	stable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/stable"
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
	var staticExtra shared.StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return nil, nil, err
	}

	return t.lazycall(ctx, &p, &staticExtra, overrides)
}

func (t *PoolTracker) lazycall(
	ctx context.Context,
	p *entity.Pool,
	staticExtra *shared.StaticExtra,
	overrides map[common.Address]gethclient.OverrideAccount,
) (poolpkg.ILazyRequest, func(*big.Int) (entity.Pool, error), error) {
	var (
		rpcRes stable.RpcResult
		flags  rpcFlags
	)

	r := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides).SetFrom(shared.AddrDummy)
	req := poolpkg.LazyRequest{Request: r}
	if err := t.vaultStub.SetOverrides(ctx, t.ethrpcClient, r, overrides); err != nil {
		return nil, nil, err
	}
	var probe [32]byte
	t.vaultStub.AddProbe(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) }, &probe)
	addRPCCalls(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) }, p.Address, t.config.VaultExplorer,
		staticExtra, t.config.ChainID, t.config.DexID, &rpcRes, &flags)

	chainID := t.config.ChainID
	return &req, func(blockNumber *big.Int) (entity.Pool, error) {
		if t.vaultStub.Unread(&rpcRes.RpcResult) {
			return t.getNewPoolState(ctx, *p, poolpkg.GetNewPoolStateParams{}, overrides)
		}
		if !t.vaultStub.Quoted(ctx, &probe) {
			return shared.Unquotable(*p, blockNumber), nil
		}
		rpcRes.IsPoolDisabled = flags.isVaultPaused || flags.isPoolPaused || flags.isPoolInRecoveryMode
		if blockNumber != nil {
			rpcRes.BlockNumber = blockNumber.Uint64()
		} else {
			rpcRes.BlockNumber = p.BlockNumber
		}
		return buildPoolState(*p, staticExtra, &rpcRes, chainID)
	}, nil
}
