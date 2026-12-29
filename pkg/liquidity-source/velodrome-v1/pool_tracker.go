package velodromev1

import (
	"context"
	"math/big"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
	logDecoder   uniswapv2.ILogDecoder
	feeTracker   IFeeTracker
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(
	config *Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
		logDecoder:   uniswapv2.NewLogDecoder(),
		feeTracker:   NewGenericFeeTracker(ethrpcClient, config.FeeTracker),
	}, nil
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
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

	var isPaused bool
	req := d.ethrpcClient.NewRequest().SetContext(ctx).AddCall(&ethrpc.Call{
		ABI:    pairFactoryABI,
		Target: d.config.FactoryAddress,
		Method: pairFactoryMethodIsPaused,
	}, []any{&isPaused})

	reserveData := d.getReserves(req, p.Address, &params)

	// balanceOf(pair) of both tokens, in the same multicall (same block) as the reserves
	var balances [2]*uint256.Int
	d.addBalanceCalls(req, p, balances[:])

	fee := d.config.Fee
	if d.feeTracker != nil {
		req = d.feeTracker.AddGetFeeCall(req, d.config.FactoryAddress, p.Address, staticExtra.Stable, &fee)
	}

	var feeVault, poolFeeVault common.Address
	var feeSplit *uint256.Int
	for method, out := range map[string]any{
		pairMethodFees:     &feeVault,
		pairMethodPoolFees: &poolFeeVault,
		pairMethodFeeSplit: &feeSplit,
	} {
		req.AddCall(&ethrpc.Call{ABI: pairABI, Target: p.Address, Method: method}, []any{out})
	}

	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}

	if balances[0] == nil || balances[1] == nil {
		// the multicall succeeded but a balanceOf did not: the pool is stored without balances, so it is not
		// checked against them
		logger.WithFields(logger.Fields{"pool_id": p.Address}).Debug("pool token balances could not be read")
		balances = [2]*uint256.Int{}
	}

	if reserveData.Reserve0 == nil || reserveData.Reserve1 == nil {
		return p, uniswapv2.ErrGetReservesUndecoded
	}

	feeKept := d.feeKept(ctx, p.Address, feeVault, poolFeeVault, feeSplit)
	return d.updatePool(p, *reserveData, isPaused, fee, feeKept, resp.BlockNumber, balances)
}

// feeKept is the percentage of the swap fee that stays in the pair's reserves. A pair without a fee vault (fees or
// poolFees) keeps all of it. One with a vault keeps none, unless it has a feeSplit: that packs, in steps of 5%, the
// part sent to the treasury (high 4 bits) and the part sent to the vault while the pair has a gauge (low 4 bits).
func (d *PoolTracker) feeKept(ctx context.Context, pair string, feeVault, poolFeeVault common.Address,
	feeSplit *uint256.Int) uint8 {
	if feeVault == (common.Address{}) && poolFeeVault == (common.Address{}) {
		return 100
	}
	if feeSplit == nil || !feeSplit.LtUint64(1<<8) {
		return 0
	}
	split := uint8(feeSplit.Uint64())
	left := split >> 4
	if toVault := split % 16; toVault > 0 && d.hasActiveGauge(ctx, pair, split) {
		left += toVault
	}
	return 100 - 5*min(left, 20)
}

// hasActiveGauge reads the pair's flag from storage. It is true when the flag cannot be read.
func (d *PoolTracker) hasActiveGauge(ctx context.Context, pair string, feeSplit uint8) bool {
	flag, ok := gaugeFlagByExchange[d.config.DexID]
	if !ok {
		return true
	}
	word, err := d.ethrpcClient.GetETHClient().StorageAt(ctx, common.HexToAddress(pair),
		common.BigToHash(big.NewInt(flag.slot)), nil)
	if err != nil || len(word) != common.HashLength || word[common.HashLength-1] != feeSplit {
		logger.WithFields(logger.Fields{"pool_id": pair, "error": err}).Warn("could not read the gauge flag")
		return true
	}
	return word[common.HashLength-1-flag.byteIdx] != 0
}

// addBalanceCalls appends a balanceOf(pair) call per pool token to req, filling bals after the aggregate.
func (d *PoolTracker) addBalanceCalls(req *ethrpc.Request, p entity.Pool, bals []*uint256.Int) {
	if len(p.Tokens) != len(bals) {
		return
	}
	poolAddr := common.HexToAddress(p.Address)
	for i, token := range p.Tokens {
		req.AddCall(&ethrpc.Call{
			ABI:    abi.Erc20ABI,
			Target: token.Address,
			Method: abi.Erc20BalanceOfMethod,
			Params: []any{poolAddr},
		}, []any{&bals[i]})
	}
}

func (d *PoolTracker) getReserves(req *ethrpc.Request, poolAddress string, params *pool.GetNewPoolStateParams) *ReserveData {
	reserveData, blockNumber, err := d.getReservesFromLogs(params)
	if err != nil || reserveData.IsZero() {
		result, _ := d.getReservesFromRPCNode(req, poolAddress)
		return result
	}
	req.SetBlockNumber(blockNumber)
	return &reserveData
}

func (d *PoolTracker) updatePool(
	p entity.Pool,
	reserveData ReserveData,
	isPaused bool,
	fee uint64,
	feeKept uint8,
	blockNumber *big.Int,
	balances [2]*uint256.Int,
) (entity.Pool, error) {
	if p.BlockNumber > blockNumber.Uint64() {
		return p, nil
	}

	poolExtra := PoolExtra{
		IsPaused: isPaused,
		Fee:      fee,
		FeeKept:  feeKept,
		Balance0: balances[0],
		Balance1: balances[1],
	}
	poolExtraBytes, err := json.Marshal(poolExtra)
	if err != nil {
		return p, err
	}

	p.Reserves = entity.PoolReserves{
		reserveData.Reserve0.String(),
		reserveData.Reserve1.String(),
	}
	p.Extra = string(poolExtraBytes)
	p.BlockNumber = blockNumber.Uint64()
	p.Timestamp = int64(reserveData.BlockTimestampLast)

	return p, nil
}

func (d *PoolTracker) getReservesFromRPCNode(req *ethrpc.Request, poolAddress string) (*ReserveData,
	*ethrpc.Request) {
	var getReservesResult ReserveData
	return &getReservesResult, req.AddCall(&ethrpc.Call{
		ABI:    pairABI,
		Target: poolAddress,
		Method: pairMethodGetReserves,
	}, []any{&getReservesResult})
}

func (d *PoolTracker) getReservesFromLogs(params *pool.GetNewPoolStateParams) (ReserveData, *big.Int, error) {
	if len(params.Logs) == 0 || d.logDecoder == nil {
		return ReserveData{}, nil, nil
	}
	return d.logDecoder.Decode(params.Logs, params.BlockHeaders)
}
