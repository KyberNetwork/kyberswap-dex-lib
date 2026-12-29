package lazy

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
	stablemetang "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/stable-meta-ng"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *shared.Config
	ethrpcClient *ethrpc.Client
	logger       logger.Logger
}

var _ = pooltrack.RegisterFactoryCE(stablemetang.DexType, NewPoolTracker)

func NewPoolTracker(
	config *shared.Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	lg := logger.WithFields(logger.Fields{
		"dexId":   config.DexID,
		"dexType": stablemetang.DexType,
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

	var staticExtra stablemetang.StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return entity.Pool{}, err
	}

	d := &rpcData{balances: make([]*uint256.Int, len(p.Tokens))}
	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).
		SetFrom(shared.AddrDummy) // poolMethodStoredRates behaves differently for tx.origin == 0
	addRPCCalls(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) }, p.Address, d)

	if res, err := req.TryBlockAndAggregate(); err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to aggregate call pool data")
		return entity.Pool{}, err
	} else if res.BlockNumber != nil {
		p.BlockNumber = res.BlockNumber.Uint64()
	}

	return buildPoolState(lg, p, d)
}

type rpcData struct {
	initialA, futureA, initialATime, futureATime, swapFee, adminFee, offpegFeeMultiplier, lpSupply *uint256.Int
	storedRates                                                                                    [shared.MaxTokenCount]*uint256.Int
	balances                                                                                       []*uint256.Int
}

func addRPCCalls(addFn func(*ethrpc.Call, []any), poolAddress string, d *rpcData) {
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: stablemetang.PoolMethodInitialA}, []any{&d.initialA})
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: stablemetang.PoolMethodFutureA}, []any{&d.futureA})
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: stablemetang.PoolMethodInitialATime}, []any{&d.initialATime})
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: stablemetang.PoolMethodFutureATime}, []any{&d.futureATime})
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: stablemetang.PoolMethodFee}, []any{&d.swapFee})
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: stablemetang.PoolMethodAdminFee}, []any{&d.adminFee})
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: shared.ERC20MethodTotalSupply}, []any{&d.lpSupply})
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: stablemetang.PoolMethodStoredRates}, []any{&d.storedRates})
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: stablemetang.PoolMethodGetBalances}, []any{&d.balances})
	addFn(&ethrpc.Call{ABI: stablemetang.CurveStableMetaNGABI, Target: poolAddress, Method: stablemetang.PoolMethodOffpegFeeMul}, []any{&d.offpegFeeMultiplier})
}

func buildPoolState(lg logger.Logger, p entity.Pool, d *rpcData) (entity.Pool, error) {
	numTokens := len(p.Tokens)
	var extra = stablemetang.Extra{
		InitialA:            d.initialA,
		FutureA:             d.futureA,
		InitialATime:        int64(d.initialATime.Uint64()),
		FutureATime:         int64(d.futureATime.Uint64()),
		SwapFee:             d.swapFee,
		AdminFee:            d.adminFee,
		OffpegFeeMultiplier: d.offpegFeeMultiplier,
	}

	if err := updateRateMultipliers(lg, &extra, numTokens, d.storedRates[:numTokens]); err != nil {
		// if the rates is invalid then clear the pool and return err=nil
		p.Timestamp = time.Now().Unix()
		p.Reserves = make(entity.PoolReserves, len(d.balances)+1)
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

	var reserves = make(entity.PoolReserves, 0, len(d.balances)+1)
	for _, b := range d.balances {
		if b == nil {
			return entity.Pool{}, stablemetang.ErrInvalidReserve
		}
		reserves = append(reserves, b.Dec())
	}
	if d.lpSupply == nil {
		return entity.Pool{}, stablemetang.ErrInvalidReserve
	}
	reserves = append(reserves, d.lpSupply.Dec())

	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	p.Reserves = reserves

	return p, nil
}

func updateRateMultipliers(lg logger.Logger, extra *stablemetang.Extra, numTokens int, customRates []*uint256.Int) error {
	extra.RateMultipliers = make([]uint256.Int, numTokens)
	lg.Debugf("pool use stored rate %v", customRates)

	for i := range numTokens {
		if customRates[i] == nil {
			return stablemetang.ErrInvalidStoredRates
		}
		extra.RateMultipliers[i].Set(customRates[i])
	}
	return nil
}
