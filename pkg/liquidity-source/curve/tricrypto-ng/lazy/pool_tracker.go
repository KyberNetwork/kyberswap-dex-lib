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
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/shared"
	tricryptong "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/tricrypto-ng"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *shared.Config
	ethrpcClient *ethrpc.Client
	logger       logger.Logger
}

var _ = pooltrack.RegisterFactoryCE(tricryptong.DexType, NewPoolTracker)

func NewPoolTracker(
	config *shared.Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	lg := logger.WithFields(logger.Fields{
		"dexId":   config.DexID,
		"dexType": tricryptong.DexType,
	})

	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
		logger:       lg,
	}, nil
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params poolpkg.GetNewPoolStateParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, params, nil)
}

func (t *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params poolpkg.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return t.getNewPoolState(ctx, p, poolpkg.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (t *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ poolpkg.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	lg := t.logger.WithFields(logger.Fields{"poolAddress": p.Address})
	lg.Info("Start updating state ...")
	defer func() { lg.Info("Finish updating state.") }()

	numTokens := len(p.Tokens)
	numDepCoins := numTokens - 1
	d := newRPCData(numTokens, numDepCoins)

	calls := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).SetFrom(shared.AddrDummy)
	addRPCCalls(func(c *ethrpc.Call, o []any) { calls.AddCall(c, o) }, p.Address, d)
	t.config.AddBlockTimestampCall(func(c *ethrpc.Call, o []any) { calls.AddCall(c, o) }, &d.blockTimestamp)

	res, err := calls.TryBlockAndAggregate()
	if err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to aggregate call pool data")
		return entity.Pool{}, err
	}
	if res.BlockNumber != nil {
		p.BlockNumber = res.BlockNumber.Uint64()
	}

	return buildPoolState(ctx, t, lg, p, d, res.BlockNumber, overrides)
}

type rpcData struct {
	d, feeGamma, midFee, outFee, futureAGammaTime, futureAGamma, initialAGammaTime, initialAGamma *uint256.Int
	xcpProfit, virtualPrice, allowedExtraProfit, adjustmentStep, lpSupply, rebalancingParams      *uint256.Int
	balances, priceScales, priceOracles, lastPrices                                               []*uint256.Int
	blockTimestamp                                                                                *uint256.Int
}

func newRPCData(numTokens, numDepCoins int) *rpcData {
	return &rpcData{
		balances:     make([]*uint256.Int, numTokens),
		priceScales:  make([]*uint256.Int, numDepCoins),
		priceOracles: make([]*uint256.Int, numDepCoins),
		lastPrices:   make([]*uint256.Int, numDepCoins),
	}
}

func addRPCCalls(addFn func(*ethrpc.Call, []any), poolAddress string, d *rpcData) {
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodD}, []any{&d.d})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodFeeGamma}, []any{&d.feeGamma})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodMidFee}, []any{&d.midFee})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodOutFee}, []any{&d.outFee})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodFutureAGammaTime}, []any{&d.futureAGammaTime})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodFutureAGamma}, []any{&d.futureAGamma})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodInitialAGammaTime}, []any{&d.initialAGammaTime})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodInitialAGamma}, []any{&d.initialAGamma})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodXcpProfit}, []any{&d.xcpProfit})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodVirtualPrice}, []any{&d.virtualPrice})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodAllowedExtraProfit}, []any{&d.allowedExtraProfit})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodAdjustmentStep}, []any{&d.adjustmentStep})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: shared.ERC20MethodTotalSupply}, []any{&d.lpSupply})
	addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodPackedRebalancingParams}, []any{&d.rebalancingParams})
	for i := range d.balances {
		addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodBalances, Params: []any{uint256.NewInt(uint64(i))}}, []any{&d.balances[i]})
	}
	for i := range d.priceScales {
		addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodPriceScale, Params: []any{uint256.NewInt(uint64(i))}}, []any{&d.priceScales[i]})
		addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodPriceOracle, Params: []any{uint256.NewInt(uint64(i))}}, []any{&d.priceOracles[i]})
		addFn(&ethrpc.Call{ABI: tricryptong.CurveTricryptoNGABI, Target: poolAddress, Method: tricryptong.PoolMethodLastPrices, Params: []any{uint256.NewInt(uint64(i))}}, []any{&d.lastPrices[i]})
	}
}

func buildPoolState(ctx context.Context, t *PoolTracker, lg logger.Logger, p entity.Pool, d *rpcData,
	block *big.Int, overrides map[common.Address]gethclient.OverrideAccount) (entity.Pool, error) {
	var extra = tricryptong.Extra{
		InitialA:           new(uint256.Int).Rsh(d.initialAGamma, 128),
		InitialGamma:       new(uint256.Int).And(d.initialAGamma, tricryptong.PriceMask),
		InitialAGammaTime:  int64(d.initialAGammaTime.Uint64()),
		FutureA:            new(uint256.Int).Rsh(d.futureAGamma, 128),
		FutureGamma:        new(uint256.Int).And(d.futureAGamma, tricryptong.PriceMask),
		FutureAGammaTime:   int64(d.futureAGammaTime.Uint64()),
		D:                  d.d,
		FeeGamma:           d.feeGamma,
		MidFee:             d.midFee,
		OutFee:             d.outFee,
		LpSupply:           d.lpSupply,
		XcpProfit:          d.xcpProfit,
		VirtualPrice:       d.virtualPrice,
		AllowedExtraProfit: d.allowedExtraProfit,
		AdjustmentStep:     d.adjustmentStep,
	}
	now := time.Now().Unix()
	if d.rebalancingParams != nil {
		if maTime := tricryptong.MaTimeFromRebalancingParams(d.rebalancingParams); !maTime.IsZero() {
			// A failed read skips the oracle carry (no stamp, no MaTime) rather than the refresh.
			if readAt, err := shared.BlockTimestamp(ctx, t.ethrpcClient, overrides, block, d.blockTimestamp); err != nil {
				lg.WithFields(logger.Fields{"error": err}).Warn("failed to read the block timestamp, oracle carry skipped")
			} else {
				extra.MaTime = maTime
				extra.PriceOracleTimestamp = readAt
			}
		}
	}
	extra.PriceScale = make([]uint256.Int, len(d.priceScales))
	lo.ForEach(d.priceScales, func(item *uint256.Int, i int) { extra.PriceScale[i].Set(item) })
	extra.PriceOracle = make([]uint256.Int, len(d.priceOracles))
	lo.ForEach(d.priceOracles, func(item *uint256.Int, i int) { extra.PriceOracle[i].Set(item) })
	extra.LastPrices = make([]uint256.Int, len(d.lastPrices))
	lo.ForEach(d.lastPrices, func(item *uint256.Int, i int) { extra.LastPrices[i].Set(item) })

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to marshal extra data")
		return entity.Pool{}, err
	}

	var reserves = make(entity.PoolReserves, 0, len(d.balances))
	for _, b := range d.balances {
		if b == nil {
			return entity.Pool{}, tricryptong.ErrInvalidReserve
		}
		reserves = append(reserves, b.Dec())
	}

	p.Extra = string(extraBytes)
	p.Timestamp = now
	p.Reserves = reserves

	return p, nil
}
