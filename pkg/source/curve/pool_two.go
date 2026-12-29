package curve

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

func (d *PoolsListUpdater) getNewPoolsTypeTwo(
	ctx context.Context,
	poolAndRegistries []PoolAndRegistries,
) ([]entity.Pool, error) {
	var (
		coins    = make([][8]common.Address, len(poolAndRegistries))
		decimals = make([][8]*uint256.Int, len(poolAndRegistries))
		lpTokens = make([]common.Address, len(poolAndRegistries))
	)

	calls := d.ethrpcClient.NewRequest().SetContext(ctx)

	for i, poolAndRegistry := range poolAndRegistries {
		calls.AddCall(&ethrpc.Call{
			ABI:    poolAndRegistry.RegistryOrFactoryABI,
			Target: poolAndRegistry.RegistryOrFactoryAddress,
			Method: registryOrFactoryMethodGetCoins,
			Params: []any{poolAndRegistry.PoolAddress},
		}, []any{&coins[i]}).AddCall(&ethrpc.Call{
			ABI:    poolAndRegistry.RegistryOrFactoryABI,
			Target: poolAndRegistry.RegistryOrFactoryAddress,
			Method: registryOrFactoryMethodGetDecimals,
			Params: []any{poolAndRegistry.PoolAddress},
		}, []any{&decimals[i]}).AddCall(&ethrpc.Call{
			ABI:    twoABI,
			Target: poolAndRegistry.PoolAddress.Hex(),
			Method: poolMethodToken,
		}, []any{&lpTokens[i]})
	}

	if _, err := calls.Aggregate(); err != nil {
		logger.Errorf("failed to aggregate call to get pool data, err: %v", err)
		return nil, err
	}

	var pools = make([]entity.Pool, len(poolAndRegistries))
	for i := range poolAndRegistries {
		var reserves entity.PoolReserves
		var tokens []*entity.PoolToken
		var staticExtra = PoolTwoStaticExtra{
			LpToken: hexutil.Encode(lpTokens[i][:]),
		}
		for j := range coins[i] {
			coinAddress := convertToEtherAddress(coins[i][j].Hex(), d.config.ChainID)
			if strings.EqualFold(coinAddress, addressZero) {
				break
			}
			precision := precisionMultiplier(18, decimals[i][j])
			staticExtra.PrecisionMultipliers = append(staticExtra.PrecisionMultipliers, precision.String())
			reserves = append(reserves, zeroString)
			tokens = append(tokens, &entity.PoolToken{
				Address:   strings.ToLower(coinAddress),
				Swappable: true,
			})
		}
		staticExtraBytes, err := json.Marshal(staticExtra)
		if err != nil {
			logger.Errorf("failed to marshal static extra data, err: %v", err)
			return nil, err
		}

		pools[i] = entity.Pool{
			Address:     hexutil.Encode(poolAndRegistries[i].PoolAddress[:]),
			Exchange:    DexTypeCurve,
			Type:        PoolTypeTwo,
			Timestamp:   time.Now().Unix(),
			Reserves:    reserves,
			Tokens:      tokens,
			StaticExtra: string(staticExtraBytes),
		}
	}

	return pools, nil
}

func (d *PoolTracker) getNewPoolStateTypeTwo(
	ctx context.Context,
	p entity.Pool,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	logger.Infof("[Curve] Start getting new state of pool %v with type %v", p.Address, p.Type)

	var (
		a, dExtra, gamma, feeGamma, midFee, outFee, futureAGammaTime, futureAGamma, initialAGammaTime, initialAGamma *uint256.Int
		lastPriceTimestamp, lpSupply, xcpProfit, virtualPrice, allowedExtraProfit, adjustmentStep, maHalfTime        *uint256.Int
		priceScale, priceOracle, lastPrices                                                                          *uint256.Int

		balances = make([]*uint256.Int, len(p.Tokens))
	)

	calls := d.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).SetFrom(AddrDummy).
		AddCall(&ethrpc.Call{
			ABI:    twoABI,
			Target: p.Address,
			Method: poolMethodA,
		}, []any{&a}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodD,
	}, []any{&dExtra}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodGamma,
	}, []any{&gamma}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodFeeGamma,
	}, []any{&feeGamma}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodMidFee,
	}, []any{&midFee}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodOutFee,
	}, []any{&outFee}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodFutureAGammaTime,
	}, []any{&futureAGammaTime}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodFutureAGamma,
	}, []any{&futureAGamma}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodInitialAGammaTime,
	}, []any{&initialAGammaTime}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodInitialAGamma,
	}, []any{&initialAGamma}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodLastPricesTimestamp,
	}, []any{&lastPriceTimestamp}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodXcpProfit,
	}, []any{&xcpProfit}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodVirtualPrice,
	}, []any{&virtualPrice}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodAllowedExtraProfit,
	}, []any{&allowedExtraProfit}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodAdjustmentStep,
	}, []any{&adjustmentStep}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodMaHalfTime,
	}, []any{&maHalfTime}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodPriceScale,
	}, []any{&priceScale}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodPriceOracle,
	}, []any{&priceOracle}).AddCall(&ethrpc.Call{
		ABI:    twoABI,
		Target: p.Address,
		Method: poolMethodLastPrices,
	}, []any{&lastPrices})

	lpToken := p.GetLpToken()
	if len(lpToken) > 0 {
		calls.AddCall(&ethrpc.Call{
			ABI:    erc20ABI,
			Target: lpToken,
			Method: erc20MethodTotalSupply,
		}, []any{&lpSupply})
	}

	for i := range p.Tokens {
		calls.AddCall(&ethrpc.Call{
			ABI:    twoABI,
			Target: p.Address,
			Method: poolMethodBalances,
			Params: []any{uint256.NewInt(uint64(i))},
		}, []any{&balances[i]})
	}

	resp, err := calls.Aggregate()
	if err != nil {
		logger.WithFields(logger.Fields{
			"poolAddress": p.Address,
			"poolType":    p.Type,
			"error":       err,
		}).Errorf("failed to aggregate call pool data")
		return entity.Pool{}, err
	}
	if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}

	var (
		reserves = make(entity.PoolReserves, len(balances))
	)
	for i := range p.Tokens {
		reserves[i] = balances[i].String()
	}

	if lpSupply == nil {
		return entity.Pool{}, fmt.Errorf("failed to get total supply of pool %s", p.Address)
	}

	var extra = PoolTwoExtra{
		A:                  a.String(),
		D:                  dExtra.String(),
		Gamma:              gamma.String(),
		FeeGamma:           feeGamma.String(),
		MidFee:             midFee.String(),
		OutFee:             outFee.String(),
		FutureAGammaTime:   int64(futureAGammaTime.Uint64()),
		FutureAGamma:       futureAGamma.String(),
		InitialAGammaTime:  int64(initialAGammaTime.Uint64()),
		InitialAGamma:      initialAGamma.String(),
		PriceScale:         priceScale.String(),
		LastPrices:         lastPrices.String(),
		PriceOracle:        priceOracle.String(),
		LpSupply:           lpSupply.String(),
		XcpProfit:          xcpProfit.String(),
		VirtualPrice:       virtualPrice.String(),
		AllowedExtraProfit: allowedExtraProfit.String(),
		AdjustmentStep:     adjustmentStep.String(),
		MaHalfTime:         maHalfTime.String(),

		LastPricesTimestamp: int64(lastPriceTimestamp.Uint64()),
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		logger.WithFields(logger.Fields{
			"poolAddress": p.Address,
			"poolType":    p.Type,
			"error":       err,
		}).Errorf("failed to marshal extra data")
		return entity.Pool{}, err
	}

	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	p.Reserves = reserves

	logger.Infof("[Curve] Finish getting new state of pool %v with type %v", p.Address, p.Type)

	return p, nil
}
