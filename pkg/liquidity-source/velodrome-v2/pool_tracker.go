package velodromev2

import (
	"context"
	"math/big"
	"time"

	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(
	config *Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	if err := config.TokenTax.Validate(); err != nil {
		return nil, err
	}
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}, nil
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

func (d *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	startTime := time.Now()

	logger.WithFields(logger.Fields{"pool_id": p.Address}).Info("Started getting new pool state")
	defer func() {
		logger.
			WithFields(
				logger.Fields{
					"pool_id":     p.Address,
					"duration_ms": time.Since(startTime).Milliseconds(),
				},
			).
			Info("Finished getting new pool state")
	}()

	var staticExtra PoolStaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}

	reserveData, isPaused, fee, block, err := d.getPoolData(ctx, p.Address, staticExtra.Stable, overrides)
	if err != nil {
		return p, err
	}
	if p.BlockNumber > block.Uint64() { // a stale read: the pool is kept as it is
		return p, nil
	}
	taxInfo := d.trackTokenTax(ctx, p, block, len(overrides) > 0, time.Now().Unix())

	return d.updatePool(p, reserveData, isPaused, fee, taxInfo, block.Uint64())
}

func (d *PoolTracker) getPoolData(
	ctx context.Context,
	poolAddress string,
	stable bool,
	overrides map[common.Address]gethclient.OverrideAccount,
) (ReserveData, bool, uint64, *big.Int, error) {
	var (
		isPaused          bool
		fee               *uint256.Int
		getReservesResult = GetReservesResult{
			Reserve0: new(uint256.Int),
			Reserve1: new(uint256.Int),
		}
	)

	req := d.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides)

	req.AddCall(&ethrpc.Call{
		ABI:    poolFactoryABI,
		Target: d.config.FactoryAddress,
		Method: poolFactoryMethodIsPaused,
		Params: nil,
	}, []any{&isPaused})
	req.AddCall(&ethrpc.Call{
		ABI:    poolFactoryABI,
		Target: d.config.FactoryAddress,
		Method: poolFactoryMethodGetFee,
		Params: []any{common.HexToAddress(poolAddress), stable},
	}, []any{&fee})
	req.AddCall(&ethrpc.Call{
		ABI:    poolABI,
		Target: poolAddress,
		Method: poolMethodGetReserves,
		Params: nil,
	}, []any{&getReservesResult})

	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return ReserveData{}, false, 0, nil, err
	}

	return ReserveData{
		Reserve0: getReservesResult.Reserve0,
		Reserve1: getReservesResult.Reserve1,
	}, isPaused, fee.Uint64(), resp.BlockNumber, nil
}

func (d *PoolTracker) updatePool(
	pool entity.Pool,
	reserveData ReserveData,
	isPaused bool,
	fee uint64,
	taxInfo *tokentax.TaxInfo,
	blockNumber uint64) (entity.Pool, error) {
	if reserveData.Reserve0 == nil || reserveData.Reserve1 == nil { // getReserves failed in the multicall
		return pool, uniswapv2.ErrGetReservesUndecoded
	}

	poolExtra := PoolExtra{
		IsPaused: isPaused,
		Fee:      fee,
		TaxInfo:  taxInfo,
	}
	poolExtraBytes, err := json.Marshal(poolExtra)
	if err != nil {
		return pool, err
	}

	pool.Reserves = entity.PoolReserves{
		reserveData.Reserve0.String(),
		reserveData.Reserve1.String(),
	}
	pool.Extra = string(poolExtraBytes)
	pool.BlockNumber = blockNumber
	pool.Timestamp = time.Now().Unix()

	return pool, nil
}
