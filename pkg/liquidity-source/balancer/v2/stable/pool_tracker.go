package stable

import (
	"context"
	"errors"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/shared"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

var ErrReserveNotFound = errors.New("reserve not found")

type PoolTracker struct {
	config       *shared.Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(
	config *shared.Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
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
	logger.WithFields(logger.Fields{
		"dexId":       t.config.DexID,
		"dexType":     DexType,
		"poolAddress": p.Address,
	}).Info("Start updating state ...")

	defer func() {
		logger.WithFields(logger.Fields{
			"dexId":       t.config.DexID,
			"dexType":     DexType,
			"poolAddress": p.Address,
		}).Info("Finish updating state.")
	}()

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		logger.WithFields(logger.Fields{
			"dexId":       t.config.DexID,
			"dexType":     DexType,
			"poolAddress": p.Address,
		}).Error(err.Error())

		return p, err
	}

	var oldExtra Extra
	if err := json.Unmarshal([]byte(p.Extra), &oldExtra); err != nil {
		logger.WithFields(logger.Fields{
			"dexId":       t.config.DexID,
			"dexType":     DexType,
			"poolAddress": p.Address,
		}).Error(err.Error())

		return p, err
	}
	scalingFactors := oldExtra.ScalingFactors

	// call RPC
	rpcRes, err := t.queryRPC(ctx, p.Address, p.Tokens, staticExtra.PoolID, staticExtra.Vault, staticExtra.PoolType, overrides)
	if err != nil {
		return p, err
	}

	var (
		amp                       = rpcRes.Amp
		swapFeePercentage         = rpcRes.SwapFeePercentage
		protocolSwapFeePercentage = rpcRes.ProtocolSwapFeePercentage
		poolTokens                = rpcRes.PoolTokens
		pausedState               = rpcRes.PausedState
		blockNumber               = rpcRes.BlockNumber
	)

	if staticExtra.PoolType == poolTypeMetaStable || staticExtra.PoolType == poolTypeLegacyMetaStable {
		scalingFactors = rpcRes.ScalingFactors
	}

	// update pool

	extra := Extra{
		Amp:                       amp,
		SwapFeePercentage:         swapFeePercentage,
		ProtocolSwapFeePercentage: protocolSwapFeePercentage,
		ScalingFactors:            scalingFactors,
		Paused:                    !isNotPaused(pausedState),
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		logger.WithFields(logger.Fields{
			"dexId":       t.config.DexID,
			"dexType":     DexType,
			"poolAddress": p.Address,
		}).Error(err.Error())

		return p, err
	}

	reserves, err := t.initReserves(p, poolTokens)
	if err != nil {
		return p, err
	}

	p.BlockNumber = blockNumber
	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	p.Reserves = reserves

	return p, nil
}

func (t *PoolTracker) initReserves(
	p entity.Pool,
	poolTokens PoolTokens,
) ([]string, error) {
	reserveByToken := make(map[string]*uint256.Int)
	for idx, token := range poolTokens.Tokens {
		addr := hexutil.Encode(token[:])
		reserveByToken[addr] = poolTokens.Balances[idx]
	}

	reserves := make([]string, len(p.Tokens))
	for idx, token := range p.Tokens {
		r, ok := reserveByToken[token.Address]
		if !ok {
			logger.WithFields(logger.Fields{
				"dexId":       t.config.DexID,
				"dexType":     DexType,
				"poolAddress": p.Address,
			}).Error("can not get reserve")

			return nil, ErrReserveNotFound
		}

		reserves[idx] = r.String()
	}

	return reserves, nil
}

func (t *PoolTracker) queryRPC(
	ctx context.Context,
	poolAddress string,
	tokens []*entity.PoolToken,
	poolID string,
	vault string,
	poolType string,
	overrides map[common.Address]gethclient.OverrideAccount,
) (*rpcRes, error) {
	var (
		poolTokens                                   PoolTokens
		protocolSwapFeePercentage, swapFeePercentage *uint256.Int
		pausedState                                  PausedState
		ampParams                                    AmplificationParameter
		scalingFactors                               []*uint256.Int
		rateCaches                                   = make([]priceRateCache, len(tokens))
	)

	req := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides)

	req.AddCall(&ethrpc.Call{
		ABI:    shared.VaultABI,
		Target: vault,
		Method: shared.VaultMethodGetPoolTokens,
		Params: []any{common.HexToHash(poolID)},
	}, []any{&poolTokens})

	req.AddCall(&ethrpc.Call{
		ABI:    poolABI,
		Target: poolAddress,
		Method: poolMethodGetAmplificationParameter,
	}, []any{&ampParams})

	req.AddCall(&ethrpc.Call{
		ABI:    poolABI,
		Target: poolAddress,
		Method: poolMethodGetSwapFeePercentage,
	}, []any{&swapFeePercentage})

	req.AddCall(&ethrpc.Call{
		ABI:    poolABI,
		Target: poolAddress,
		Method: poolMethodGetPausedState,
	}, []any{&pausedState})

	if poolType == poolTypeMetaStable || poolType == poolTypeLegacyMetaStable {
		req.AddCall(&ethrpc.Call{
			ABI:    poolABI,
			Target: poolAddress,
			Method: poolMethodGetScalingFactors,
		}, []any{&scalingFactors})
		for i, token := range tokens {
			req.AddCall(&ethrpc.Call{
				ABI:    poolABI,
				Target: poolAddress,
				Method: poolMethodGetPriceRateCache,
				Params: []any{common.HexToAddress(token.Address)},
			}, []any{&rateCaches[i]})
		}
	}

	if t.config.ProtocolFeesCollector != "" {
		req.AddCall(&ethrpc.Call{
			ABI:    shared.ProtocolFeesCollectorABI,
			Target: t.config.ProtocolFeesCollector,
			Method: protocolMethodGetSwapFeePercentage,
		}, []any{&protocolSwapFeePercentage})
	}

	res, err := req.TryBlockAndAggregate()
	if err != nil {
		logger.WithFields(logger.Fields{
			"dexId":       t.config.DexID,
			"dexType":     DexType,
			"poolAddress": poolAddress,
		}).Error(err.Error())

		return nil, err
	}

	if fresh := t.refreshedScalingFactors(ctx, poolAddress, tokens, rateCaches, overrides); fresh != nil {
		scalingFactors = fresh
	}

	return &rpcRes{
		Amp:                       ampParams.Value,
		PoolTokens:                poolTokens,
		SwapFeePercentage:         swapFeePercentage,
		ProtocolSwapFeePercentage: protocolSwapFeePercentage,
		ScalingFactors:            scalingFactors,
		PausedState:               pausedState,
		BlockNumber:               res.BlockNumber.Uint64(),
	}, nil
}

type priceRateCache struct {
	Rate, Duration, Expires *uint256.Int
}

// refreshedScalingFactors returns the scaling factors a swap would use when a cached rate has expired, else nil.
// The swap refreshes such a rate first, so the same call does it before it reads the factors.
// It reads the latest block: on Arbitrum the multicall returns the L1 block number, which cannot be pinned.
func (t *PoolTracker) refreshedScalingFactors(
	ctx context.Context,
	poolAddress string,
	tokens []*entity.PoolToken,
	rateCaches []priceRateCache,
	overrides map[common.Address]gethclient.OverrideAccount,
) []*uint256.Int {
	req := t.ethrpcClient.R().SetContext(ctx).SetOverrides(overrides)
	now := uint256.NewInt(uint64(time.Now().Unix()))
	for i, cache := range rateCaches {
		if cache.Rate == nil || cache.Rate.IsZero() || cache.Expires == nil || !now.Gt(cache.Expires) {
			continue
		}
		req.AddCall(&ethrpc.Call{
			ABI:    poolABI,
			Target: poolAddress,
			Method: poolMethodUpdatePriceRateCache,
			Params: []any{common.HexToAddress(tokens[i].Address)},
		}, []any{&struct{}{}}) // returns nothing
	}
	if len(req.Calls) == 0 {
		return nil
	}

	var scalingFactors []*uint256.Int
	req.AddCall(&ethrpc.Call{
		ABI:    poolABI,
		Target: poolAddress,
		Method: poolMethodGetScalingFactors,
	}, []any{&scalingFactors})
	if _, err := req.TryAggregate(); err != nil {
		logger.WithFields(logger.Fields{"poolAddress": poolAddress, "error": err}).
			Warn("can not refresh the expired rates, keeping the cached ones")
		return nil
	}
	return scalingFactors
}

func isNotPaused(pausedState PausedState) bool {
	return time.Now().Unix() > int64(pausedState.BufferPeriodEndTime.Uint64()) || !pausedState.Paused
}
