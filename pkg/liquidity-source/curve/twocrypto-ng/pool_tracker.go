package twocryptong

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
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *shared.Config
	ethrpcClient *ethrpc.Client
	logger       logger.Logger
}

var _ = pooltrack.RegisterBackupFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(
	config *shared.Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	lg := logger.WithFields(logger.Fields{
		"dexId":   config.DexID,
		"dexType": DexType,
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

	var (
		math, policy common.Address
		v21d         V21dRPC
		v3           V3RPC

		d, feeGamma, midFee, outFee, futureAGammaTime, futureAGamma, initialAGammaTime, initialAGamma *uint256.Int

		xcpProfit, virtualPrice, allowedExtraProfit, adjustmentStep, lpSupply, rebalancingParams *uint256.Int

		balances = make([]*uint256.Int, len(p.Tokens))

		numDepCoins = len(p.Tokens) - 1 // other coins will have price based on the 1st coin

		// These 3 slices only has length = number of tokens - 1 (check in the contract)
		priceScales  = make([]*uint256.Int, numDepCoins)
		priceOracles = make([]*uint256.Int, numDepCoins)
		lastPrices   = make([]*uint256.Int, numDepCoins)

		blockTimestamp *uint256.Int
	)

	calls := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).SetFrom(shared.AddrDummy).
		AddCall(&ethrpc.Call{
			ABI:    CurveTwocryptoNGABI,
			Target: p.Address,
			Method: poolMethodD,
		}, []any{&d}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodFeeGamma,
	}, []any{&feeGamma}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodMidFee,
	}, []any{&midFee}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodOutFee,
	}, []any{&outFee}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodFutureAGammaTime,
	}, []any{&futureAGammaTime}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodFutureAGamma,
	}, []any{&futureAGamma}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodInitialAGammaTime,
	}, []any{&initialAGammaTime}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodInitialAGamma,
	}, []any{&initialAGamma}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodXcpProfit,
	}, []any{&xcpProfit}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodVirtualPrice,
	}, []any{&virtualPrice}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodAdjustmentStep,
	}, []any{&adjustmentStep}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: shared.ERC20MethodTotalSupply,
	}, []any{&lpSupply}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodPackedRebalancingParams,
	}, []any{&rebalancingParams}).AddCall(&ethrpc.Call{
		ABI:    CurveTwocryptoNGABI,
		Target: p.Address,
		Method: poolMethodMath,
	}, []any{&math})
	AddVersionCalls(func(c *ethrpc.Call, o []any) { calls.AddCall(c, o) }, p.Address, p.Extra, &v21d, &v3,
		&policy, &allowedExtraProfit)

	for i := range p.Tokens {
		calls.AddCall(&ethrpc.Call{
			ABI:    CurveTwocryptoNGABI,
			Target: p.Address,
			Method: poolMethodBalances,
			Params: []any{uint256.NewInt(uint64(i))},
		}, []any{&balances[i]})
	}

	for i := range numDepCoins {
		calls.AddCall(&ethrpc.Call{
			ABI:    CurveTwocryptoNGABI,
			Target: p.Address,
			Method: poolMethodPriceScale,
		}, []any{&priceScales[i]}).AddCall(&ethrpc.Call{
			ABI:    CurveTwocryptoNGABI,
			Target: p.Address,
			Method: poolMethodPriceOracle,
		}, []any{&priceOracles[i]}).AddCall(&ethrpc.Call{
			ABI:    CurveTwocryptoNGABI,
			Target: p.Address,
			Method: poolMethodLastPrices,
		}, []any{&lastPrices[i]})
	}
	t.config.AddBlockTimestampCall(func(c *ethrpc.Call, o []any) { calls.AddCall(c, o) }, &blockTimestamp)
	var block *big.Int
	if res, err := calls.TryBlockAndAggregate(); err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to aggregate call pool data")
		return entity.Pool{}, err
	} else if res.BlockNumber != nil {
		block = res.BlockNumber
		p.BlockNumber = res.BlockNumber.Uint64()
	}

	var extra = Extra{
		InitialA:           new(uint256.Int).Rsh(initialAGamma, 128),
		InitialGamma:       new(uint256.Int).And(initialAGamma, PriceMask),
		InitialAGammaTime:  int64(initialAGammaTime.Uint64()),
		FutureA:            new(uint256.Int).Rsh(futureAGamma, 128),
		FutureGamma:        new(uint256.Int).And(futureAGamma, PriceMask),
		FutureAGammaTime:   int64(futureAGammaTime.Uint64()),
		D:                  d,
		FeeGamma:           feeGamma,
		MidFee:             midFee,
		OutFee:             outFee,
		LpSupply:           lpSupply,
		XcpProfit:          xcpProfit,
		VirtualPrice:       virtualPrice,
		AllowedExtraProfit: allowedExtraProfit,
		AdjustmentStep:     adjustmentStep,
		UseCustomMath:      UseCustomMath(math),
		PolicyAddress:      PolicyHex(policy),
	}
	v21d.Apply(&extra)
	v3.Apply(&extra, rebalancingParams)
	now := time.Now().Unix()
	if rebalancingParams != nil {
		if maTime := MaTimeFromRebalancingParams(rebalancingParams); !maTime.IsZero() {
			// A failed read skips the oracle carry (no stamp, no MaTime) rather than the refresh.
			if readAt, err := shared.BlockTimestamp(ctx, t.ethrpcClient, overrides, block, blockTimestamp); err != nil {
				lg.WithFields(logger.Fields{"error": err}).Warn("failed to read the block timestamp, oracle carry skipped")
			} else {
				extra.MaTime = maTime
				extra.PriceOracleTimestamp = readAt
			}
		}
	}
	if policy != (common.Address{}) {
		var err error
		if extra.Policy, err = FetchPolicy(ctx, t.ethrpcClient, overrides, policy, block); err != nil {
			lg.WithFields(logger.Fields{"error": err}).Error("failed to fetch policy")
			return entity.Pool{}, err
		}
	}
	extra.PriceScale = make([]uint256.Int, len(priceScales))
	lo.ForEach(priceScales, func(item *uint256.Int, i int) { extra.PriceScale[i].Set(item) })
	extra.PriceOracle = make([]uint256.Int, len(priceOracles))
	lo.ForEach(priceOracles, func(item *uint256.Int, i int) { extra.PriceOracle[i].Set(item) })
	extra.LastPrices = make([]uint256.Int, len(lastPrices))
	lo.ForEach(lastPrices, func(item *uint256.Int, i int) { extra.LastPrices[i].Set(item) })

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to marshal extra data")
		return entity.Pool{}, err
	}

	var reserves = make(entity.PoolReserves, 0, len(balances)+1)
	for _, b := range balances {
		if b == nil {
			return entity.Pool{}, ErrInvalidReserve
		}
		reserves = append(reserves, b.Dec())
	}

	p.Extra = string(extraBytes)
	p.Timestamp = now
	p.Reserves = reserves

	return p, nil
}
