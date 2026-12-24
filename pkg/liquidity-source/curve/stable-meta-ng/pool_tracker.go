package stablemetang

import (
	"context"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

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
		initialA, futureA, initialATime, futureATime, swapFee, adminFee, lpSupply, offpegFeeMultiplier *uint256.Int

		numTokens = len(p.Tokens)

		balances = make([]*uint256.Int, numTokens)

		storedRates [shared.MaxTokenCount]*uint256.Int
	)

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return entity.Pool{}, err
	}

	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).
		SetFrom(shared.AddrDummy). // poolMethodStoredRates behaves differently for tx.origin == 0
		AddCall(&ethrpc.Call{
			ABI:    CurveStableMetaNGABI,
			Target: p.Address,
			Method: PoolMethodInitialA,
		}, []any{&initialA}).AddCall(&ethrpc.Call{
		ABI:    CurveStableMetaNGABI,
		Target: p.Address,
		Method: PoolMethodFutureA,
	}, []any{&futureA}).AddCall(&ethrpc.Call{
		ABI:    CurveStableMetaNGABI,
		Target: p.Address,
		Method: PoolMethodInitialATime,
	}, []any{&initialATime}).AddCall(&ethrpc.Call{
		ABI:    CurveStableMetaNGABI,
		Target: p.Address,
		Method: PoolMethodFutureATime,
	}, []any{&futureATime}).AddCall(&ethrpc.Call{
		ABI:    CurveStableMetaNGABI,
		Target: p.Address,
		Method: PoolMethodFee,
	}, []any{&swapFee}).AddCall(&ethrpc.Call{
		ABI:    CurveStableMetaNGABI,
		Target: p.Address,
		Method: PoolMethodAdminFee,
	}, []any{&adminFee}).AddCall(&ethrpc.Call{
		ABI:    CurveStableMetaNGABI,
		Target: p.Address,
		Method: shared.ERC20MethodTotalSupply,
	}, []any{&lpSupply}).AddCall(&ethrpc.Call{
		ABI:    CurveStableMetaNGABI,
		Target: p.Address,
		Method: PoolMethodStoredRates,
	}, []any{&storedRates}).AddCall(&ethrpc.Call{
		ABI:    CurveStableMetaNGABI,
		Target: p.Address,
		Method: PoolMethodGetBalances,
	}, []any{&balances}).AddCall(&ethrpc.Call{
		ABI:    CurveStableMetaNGABI,
		Target: p.Address,
		Method: PoolMethodOffpegFeeMul,
	}, []any{&offpegFeeMultiplier})

	if res, err := req.TryBlockAndAggregate(); err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to aggregate call pool data")
		return entity.Pool{}, err
	} else if res.BlockNumber != nil {
		p.BlockNumber = res.BlockNumber.Uint64()
	}

	var extra = Extra{
		InitialA:            initialA,
		FutureA:             futureA,
		InitialATime:        int64(initialATime.Uint64()),
		FutureATime:         int64(futureATime.Uint64()),
		SwapFee:             swapFee,
		AdminFee:            adminFee,
		OffpegFeeMultiplier: offpegFeeMultiplier,
	}

	if err := t.updateRateMultipliers(lg, &extra, numTokens, storedRates[:numTokens]); err != nil {
		// if the rates is invalid then clear the pool and return err=nil
		p.Timestamp = time.Now().Unix()
		p.Reserves = make(entity.PoolReserves, len(balances)+1)
		for i := range p.Reserves {
			p.Reserves[i] = "0"
		}
		return p, nil
	}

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
	if lpSupply == nil {
		return entity.Pool{}, ErrInvalidReserve
	}
	reserves = append(reserves, lpSupply.Dec())

	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	p.Reserves = reserves

	return p, nil
}

func (t *PoolTracker) updateRateMultipliers(lg logger.Logger, extra *Extra, numTokens int, customRates []*uint256.Int) error {
	extra.RateMultipliers = make([]uint256.Int, numTokens)
	lg.Debugf("pool use stored rate %v", customRates)

	for i := range numTokens {
		if customRates[i] == nil {
			return ErrInvalidStoredRates
		}
		extra.RateMultipliers[i].Set(customRates[i])
	}
	return nil
}
