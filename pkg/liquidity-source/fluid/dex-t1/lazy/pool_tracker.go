package lazy

import (
	"context"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	dexT1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-t1"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *dexT1.Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE0(dexT1.DexType, NewPoolTracker)

func NewPoolTracker(config *dexT1.Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, pool.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	d := newRPCData()
	constants := poolConstants(p)
	req := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides)
	addRPCCalls(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) }, p.Address, t.config.DexReservesResolver, d, constants)

	resp, err := req.Aggregate()
	if err != nil {
		logger.WithFields(logger.Fields{"dexType": dexT1.DexType, "error": err}).Error("Failed to get pool reserves")
		return p, err
	}

	if constants == nil {
		constants = d.constantsReader.PoolConstants()
		req2 := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides).SetBlockNumber(resp.BlockNumber)
		d.fetch.AddCalls(func(c *ethrpc.Call, o []any) { req2.AddCall(c, o) }, p.Address, t.config.DexReservesResolver, constants)
		if _, err := req2.Aggregate(); err != nil {
			return p, err
		}
	}
	p.StaticExtra, err = dexT1.PersistConstants(p.StaticExtra, t.config.DexReservesResolver, constants)
	if err != nil {
		return p, err
	}
	d.chainState, err = d.fetch.Build(d.dexVariables2)
	if err != nil {
		return p, err
	}
	if !d.chainState.OldModule {
		d.chainState.StorageUpdateThreshold, err = dexT1.StorageUpdateThreshold(ctx, t.ethrpcClient, constants.Liquidity)
		if err != nil {
			return p, err
		}
	}

	return buildPoolState(p, d, resp.BlockNumber)
}

type rpcData struct {
	poolReserves    *dexT1.PoolWithReserves
	dexVariables2   *big.Int
	chainState      *dexT1.ChainState
	fetch           *dexT1.ChainStateFetch
	constantsReader dexT1.PoolConstantsReader
}

func newRPCData() *rpcData {
	return &rpcData{
		poolReserves:  &dexT1.PoolWithReserves{},
		dexVariables2: new(big.Int),
		fetch:         dexT1.NewChainStateFetch(),
	}
}

func poolConstants(p entity.Pool) *dexT1.PoolConstants {
	var staticExtra dexT1.StaticExtra
	if len(p.StaticExtra) > 0 {
		if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
			return nil
		}
	}
	return staticExtra.Constants
}

// addRPCCalls batches reserves, dexVariables2 and, when the pool's immutable constants are cached
// in StaticExtra, every chain-state read into one aggregate. Otherwise only constantsView is added
// and the caller reads the chain state in a second aggregate pinned to the first one's block.
func addRPCCalls(addFn func(*ethrpc.Call, []any), poolAddress, resolverAddress string, d *rpcData, constants *dexT1.PoolConstants) {
	addFn(&ethrpc.Call{
		ABI:    dexT1.DexReservesResolverABI,
		Target: resolverAddress,
		Method: dexT1.DRRMethodGetPoolReservesAdjusted,
		Params: []any{common.HexToAddress(poolAddress)},
	}, []any{&d.poolReserves})
	addFn(&ethrpc.Call{
		ABI:    dexT1.StorageReadABI,
		Target: poolAddress,
		Method: dexT1.SRMethodReadFromStorage,
		Params: []any{common.HexToHash("0x1")},
	}, []any{&d.dexVariables2})
	if constants != nil {
		d.fetch.AddCalls(addFn, poolAddress, resolverAddress, constants)
	} else {
		dexT1.AddPoolConstantsCall(addFn, poolAddress, &d.constantsReader)
	}
}

func buildPoolState(p entity.Pool, d *rpcData, blockNumber *big.Int) (entity.Pool, error) {
	isSwapAndArbitragePaused := d.dexVariables2.Bit(255) == 1

	poolReserves := d.poolReserves
	extra := dexT1.PoolExtra{
		CollateralReserves:       poolReserves.CollateralReserves,
		DebtReserves:             poolReserves.DebtReserves,
		IsSwapAndArbitragePaused: isSwapAndArbitragePaused,
		DexLimits:                poolReserves.Limits,
		CenterPrice:              poolReserves.CenterPrice,
		ChainState:               d.chainState,
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		logger.WithFields(logger.Fields{"dexType": dexT1.DexType, "error": err}).Error("Error marshaling extra data")
		return p, err
	}

	p.SwapFee = float64(poolReserves.Fee.Int64()) / dexT1.FeePercentPrecision
	p.Extra = string(extraBytes)
	if blockNumber != nil {
		p.BlockNumber = blockNumber.Uint64()
	}
	p.Timestamp = time.Now().Unix()
	p.Reserves = entity.PoolReserves{
		dexT1.GetMaxReserves(
			p.Tokens[0].Decimals,
			poolReserves.Limits.WithdrawableToken0,
			poolReserves.Limits.BorrowableToken0,
			poolReserves.CollateralReserves.Token0RealReserves,
			poolReserves.DebtReserves.Token0RealReserves).String(),
		dexT1.GetMaxReserves(
			p.Tokens[1].Decimals,
			poolReserves.Limits.WithdrawableToken1,
			poolReserves.Limits.BorrowableToken1,
			poolReserves.CollateralReserves.Token1RealReserves,
			poolReserves.DebtReserves.Token1RealReserves).String(),
	}

	return p, nil
}
