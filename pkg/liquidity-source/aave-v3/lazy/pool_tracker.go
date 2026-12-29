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
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	aavev3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/aave-v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	config       *aavev3.Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(aavev3.DexType, NewPoolTracker)

func NewPoolTracker(
	config *aavev3.Config,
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

	staticExtra := aavev3.StaticExtra{}
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		logger.WithFields(logger.Fields{"pool_id": p.Address}).Error("failed to unmarshal staticExtra")
		return p, err
	}

	rd := newRPCData()
	req := d.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides)
	addRPCCalls(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) },
		staticExtra.AavePoolAddress, p.Tokens[0].Address, p.Tokens[1].Address, rd)

	resp, err := req.Aggregate()
	if err != nil {
		logger.WithFields(logger.Fields{"pool_id": p.Address}).Error("failed to getPoolData")
		return p, err
	}

	return buildPoolState(p, rd, resp.BlockNumber)
}

type rpcData struct {
	configuration aavev3.RPCConfiguration
	liquidity     uint256.Int
	totalSupply   uint256.Int
}

func newRPCData() *rpcData {
	return &rpcData{}
}

func addRPCCalls(addFn func(*ethrpc.Call, []any), poolAddress, aTokenAddress, assetToken string, d *rpcData) {
	addFn(&ethrpc.Call{
		ABI:    aavev3.PoolABI,
		Target: poolAddress,
		Method: aavev3.PoolMethodGetConfiguration,
		Params: []any{common.HexToAddress(assetToken)},
	}, []any{&d.configuration.Configuration})
	addFn(&ethrpc.Call{
		ABI:    abi.Erc20ABI,
		Target: assetToken,
		Method: abi.Erc20BalanceOfMethod,
		Params: []any{common.HexToAddress(aTokenAddress)},
	}, []any{&d.liquidity})
	addFn(&ethrpc.Call{
		ABI:    abi.Erc20ABI,
		Target: aTokenAddress,
		Method: abi.Erc20TotalSupplyMethod,
	}, []any{&d.totalSupply})
}

func buildPoolState(p entity.Pool, d *rpcData, blockNumber *big.Int) (entity.Pool, error) {
	extra := aavev3.ParseConfiguration(d.configuration.Configuration.Data.Data)
	extraBytes, err := json.Marshal(&extra)
	if err != nil {
		return entity.Pool{}, err
	}

	p.Reserves = calculateReserves(extra, d.configuration.Configuration.Data.Data, &d.liquidity, &d.totalSupply,
		p.Tokens[1].Decimals)
	if blockNumber != nil {
		p.BlockNumber = blockNumber.Uint64()
	}
	p.Timestamp = time.Now().Unix()
	p.Extra = string(extraBytes)

	return p, nil
}

func calculateReserves(extra aavev3.Extra, configuration, liquidity, totalSupply *uint256.Int, decimals uint8) entity.PoolReserves {
	supplyCap := aavev3.ParseSupplyCap(configuration)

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
		reserve0 = aavev3.NoCapReserve
	}

	var reserve1 string
	if !extra.IsActive || extra.IsPaused {
		reserve0 = "0"
		reserve1 = "0"
	} else if extra.IsFrozen {
		reserve0 = "0"
		reserve1 = liquidity.Dec()
	} else {
		reserve1 = liquidity.Dec()
	}

	return entity.PoolReserves{reserve0, reserve1}
}
