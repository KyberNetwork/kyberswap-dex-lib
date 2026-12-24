package plain

import (
	"context"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/i256"
	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/shared"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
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

	err := shared.InitDataSourceAddresses(lg, config, ethrpcClient)
	if err != nil {
		return nil, err
	}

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
		initialA, futureA, initialATime, futureATime, swapFee, adminFee, lpSupply *uint256.Int
		oracleRate                                                                *int256.Int

		numTokens = len(p.Tokens)

		balances   = make([]*uint256.Int, numTokens)
		balancesV1 = make([]*uint256.Int, numTokens)

		// for pools that have non-standard rate multipliers
		storedRates   [shared.MaxTokenCount]*uint256.Int
		registryRates [shared.MaxTokenCount]*uint256.Int
	)

	/*
		all variants of Plain pools need these common info:
			- InitialA, FutureA, InitialATime, FutureATime: to calculate A coefficient
			- SwapFee, AdminFee
			- Balances: pool can store balances themselves or call to external contract, but the `balances` method already abstract that away
		some pool variants need additional info:
			Rates: some pools don't use standard rates:
				- if they expose `stored_rates` method, use that
				- if they have `oracle` method without argument, call that to get 2nd coin's rate
				- if call to main registry `get_rates` return non empty, use that
				- otherwise leave it empty to use standard rate
	*/

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return entity.Pool{}, err
	}

	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).
		SetFrom(shared.AddrDummy). // poolMethodStoredRates behaves differently for tx.origin == 0
		AddCall(&ethrpc.Call{
			ABI:    CurvePlainABI,
			Target: p.Address,
			Method: PoolMethodInitialA,
		}, []any{&initialA}).AddCall(&ethrpc.Call{
		ABI:    CurvePlainABI,
		Target: p.Address,
		Method: PoolMethodFutureA,
	}, []any{&futureA}).AddCall(&ethrpc.Call{
		ABI:    CurvePlainABI,
		Target: p.Address,
		Method: PoolMethodInitialATime,
	}, []any{&initialATime}).AddCall(&ethrpc.Call{
		ABI:    CurvePlainABI,
		Target: p.Address,
		Method: PoolMethodFutureATime,
	}, []any{&futureATime}).AddCall(&ethrpc.Call{
		ABI:    CurvePlainABI,
		Target: p.Address,
		Method: PoolMethodFee,
	}, []any{&swapFee}).AddCall(&ethrpc.Call{
		ABI:    CurvePlainABI,
		Target: p.Address,
		Method: PoolMethodAdminFee,
	}, []any{&adminFee}).AddCall(&ethrpc.Call{
		ABI:    shared.ERC20ABI,
		Target: staticExtra.LpToken,
		Method: shared.ERC20MethodTotalSupply,
	}, []any{&lpSupply}).AddCall(&ethrpc.Call{
		ABI:    NumTokenDependedABIs[numTokens],
		Target: p.Address,
		Method: PoolMethodStoredRates,
	}, []any{&storedRates})

	if len(staticExtra.Oracle) > 0 {
		req.AddCall(&ethrpc.Call{
			ABI:    shared.OracleABI,
			Target: staticExtra.Oracle,
			Method: PoolMethodLatestAnswer,
		}, []any{&oracleRate})
	}

	if dataSourceAddresses, ok := shared.DataSourceAddresses[t.config.ChainCode]; ok {
		if mainRegistryAddress, ok := dataSourceAddresses[shared.CURVE_DATASOURCE_MAIN]; ok {
			req.AddCall(&ethrpc.Call{
				ABI:    shared.MainRegistryABI,
				Target: mainRegistryAddress,
				Method: MainRegistryMethodGetRates,
				Params: []any{common.HexToAddress(p.Address)},
			}, []any{&registryRates})
		}
	}

	for i := range p.Tokens {
		req.AddCall(&ethrpc.Call{
			ABI:    CurvePlainABI,
			Target: p.Address,
			Method: PoolMethodBalances,
			Params: []any{uint256.NewInt(uint64(i))},
		}, []any{&balances[i]}).AddCall(&ethrpc.Call{
			ABI:    GetBalances128ABI,
			Target: p.Address,
			Method: PoolMethodBalances,
			Params: []any{uint256.NewInt(uint64(i))},
		}, []any{&balancesV1[i]})
	}

	if res, err := req.TryBlockAndAggregate(); err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to aggregate call pool data")
		return entity.Pool{}, err
	} else if res.BlockNumber != nil {
		p.BlockNumber = res.BlockNumber.Uint64()
	}

	var extra = Extra{
		InitialA:     initialA,
		FutureA:      futureA,
		InitialATime: int64(initialATime.Uint64()),
		FutureATime:  int64(futureATime.Uint64()),
		SwapFee:      swapFee,
		AdminFee:     adminFee,
	}

	// first check `stored_rates`
	if checkValidCustomRates(&p, storedRates) {
		lg.Infof("use custom stored rate %v", storedRates)
		t.updateRateMultipliers(lg, &extra, numTokens, storedRates[:numTokens])
	} else if oracleRate != nil && oracleRate.Sign() != 0 && numTokens == 2 {
		// then check if there is valid answer from oracle (only valid for 2 coins pool)
		lg.Infof("use custom oracle rate %v", oracleRate)
		t.updateRateMultipliers(lg, &extra, 2, []*uint256.Int{big256.TenPow(18), i256.UnsafeToUInt256(oracleRate)})
	} else {
		// check rates from main registry
		// `rates` from registry need to be multiplied with Precision first
		for i, token := range p.Tokens {
			if registryRates[i] != nil && !registryRates[i].IsZero() {
				_, overflow := registryRates[i].MulOverflow(registryRates[i], big256.TenPow(18-token.Decimals))
				if overflow || token.Decimals > 18 {
					lg.WithFields(logger.Fields{"registryRates": registryRates}).Error("invalid stored rates")
					return entity.Pool{}, ErrInvalidStoredRates
				}
			}
		}
		if checkValidCustomRates(&p, registryRates) {
			lg.Infof("use custom registry rate %v", registryRates)
			t.updateRateMultipliers(lg, &extra, numTokens, registryRates[:numTokens])
		}
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to marshal extra data")
		return entity.Pool{}, err
	}

	var reserves = make(entity.PoolReserves, 0, len(balances)+1)
	for i := range balances {
		if balances[i] != nil {
			reserves = append(reserves, balances[i].Dec())
		} else if balancesV1[i] != nil {
			reserves = append(reserves, balancesV1[i].Dec())
		} else {
			reserves = append(reserves, "0")
		}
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

func (t *PoolTracker) updateRateMultipliers(lg logger.Logger, extra *Extra, numTokens int,
	customRates []*uint256.Int) {
	extra.RateMultipliers = make([]uint256.Int, numTokens)
	lg.Debugf("pool use stored rate %v", customRates)

	for i := range numTokens {
		extra.RateMultipliers[i].Set(customRates[i])
	}
}

func checkValidCustomRates(p *entity.Pool, customRates [8]*uint256.Int) bool {
	for i := range p.Tokens {
		standardRate := big256.TenPow(36 - p.Tokens[i].Decimals)

		// only compare if stored_rate from rpc is valid (not nil and not zero)
		if customRates[i] != nil && !customRates[i].IsZero() && !customRates[i].Eq(standardRate) {
			return true
		}
	}
	return false
}
