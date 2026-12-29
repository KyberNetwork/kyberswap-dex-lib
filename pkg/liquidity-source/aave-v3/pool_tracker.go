package aavev3

import (
	"context"
	"strings"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

// NoCapReserve is the supply-side reserve of a reserve without supply cap: 10^1000.
var NoCapReserve = "1" + strings.Repeat("0", 1000)

var _ = pooltrack.RegisterBackupFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(
	config *Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}, nil
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return d.getNewPoolState(ctx, p, params, nil)
}

func (d *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return d.getNewPoolState(ctx, p, pool.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (d *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	logger.WithFields(logger.Fields{"pool_id": p.Address}).Info("Started getting new pool state")

	staticExtra := StaticExtra{}
	err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra)
	if err != nil {
		logger.
			WithFields(logger.Fields{"pool_id": p.Address}).
			Error("failed to unmarshal staticExtra")
		return p, err
	}

	rpcData, liquidity, totalSupply, err := d.getPoolData(ctx, staticExtra.AavePoolAddress, p.Tokens[0].Address,
		p.Tokens[1].Address, overrides)
	if err != nil {
		logger.
			WithFields(logger.Fields{"pool_id": p.Address}).
			Error("failed to getPoolData")
		return p, err
	}

	newPool, err := d.updatePool(p, rpcData, liquidity, totalSupply)
	if err != nil {
		logger.
			WithFields(logger.Fields{"pool_id": p.Address}).
			Error("failed to updatePool")
		return p, err
	}

	return newPool, nil
}

func (d *PoolTracker) getPoolData(
	ctx context.Context,
	poolAddress,
	aTokenAddress,
	assetToken string,
	overrides map[common.Address]gethclient.OverrideAccount,
) (RPCConfiguration, *uint256.Int, *uint256.Int, error) {
	var rpcData RPCConfiguration
	var liquidity, totalSupply *uint256.Int

	req := d.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).AddCall(&ethrpc.Call{
		ABI:    PoolABI,
		Target: poolAddress,
		Method: PoolMethodGetConfiguration,
		Params: []any{common.HexToAddress(assetToken)},
	}, []any{&rpcData.Configuration}).AddCall(&ethrpc.Call{
		ABI:    abi.Erc20ABI,
		Target: assetToken,
		Method: abi.Erc20BalanceOfMethod,
		Params: []any{common.HexToAddress(aTokenAddress)},
	}, []any{&liquidity}).AddCall(&ethrpc.Call{
		ABI:    abi.Erc20ABI,
		Target: aTokenAddress,
		Method: abi.Erc20TotalSupplyMethod,
	}, []any{&totalSupply})

	resp, err := req.Aggregate()
	if err != nil {
		return RPCConfiguration{}, nil, nil, err
	}

	rpcData.BlockNumber = resp.BlockNumber.Uint64()

	return rpcData, liquidity, totalSupply, nil
}

func (d *PoolTracker) updatePool(pool entity.Pool, data RPCConfiguration, liquidity, totalSupply *uint256.Int) (entity.Pool,
	error) {
	extra := ParseConfiguration(data.Configuration.Data.Data)
	extraBytes, err := json.Marshal(&extra)
	if err != nil {
		return entity.Pool{}, err
	}

	pool.Reserves = d.calculateReserves(extra, data.Configuration.Data.Data, liquidity, totalSupply,
		pool.Tokens[1].Decimals)

	pool.BlockNumber = data.BlockNumber
	pool.Timestamp = time.Now().Unix()
	pool.Extra = string(extraBytes)

	return pool, nil
}

func (d *PoolTracker) calculateReserves(extra Extra, configuration, liquidity, totalSupply *uint256.Int,
	decimals uint8) entity.PoolReserves {
	supplyCap := ParseSupplyCap(configuration)

	// Calculate reserve[0] (aToken): supply cap - totalSupply
	// Supply cap is in whole tokens, need to scale by decimals
	var reserve0 string
	if supplyCap > 0 {
		// Scale supply cap by decimals. supplyCap < 2^36, so the product fits for any real decimals.
		var scaled uint256.Int
		scaled.Mul(scaled.SetUint64(supplyCap), big256.TenPow(decimals))

		// Available supply = supply cap - total supply
		if scaled.Gt(totalSupply) {
			reserve0 = scaled.Sub(&scaled, totalSupply).Dec()
		} else {
			reserve0 = "0"
		}
	} else {
		// No cap, use large default value
		reserve0 = NoCapReserve
	}

	// Handle Frozen vs Paused logic
	// Frozen: stops new supplies and borrows but allows withdrawals and repayments
	// Paused: more restrictive, blocks almost all interactions including withdrawals
	var reserve1 string
	if !extra.IsActive || extra.IsPaused {
		// Not active or paused: block all interactions
		reserve0 = "0"
		reserve1 = "0"
	} else if extra.IsFrozen {
		// Frozen: can withdraw (token[0] -> token[1]), cannot supply (token[1] -> token[0])
		// So reserve[0] (aToken) = 0 (cannot supply)
		reserve0 = "0"
		reserve1 = liquidity.Dec()
	} else {
		// Active and not frozen: allow both supply and withdraw
		reserve1 = liquidity.Dec()
	}

	return entity.PoolReserves{reserve0, reserve1}
}
