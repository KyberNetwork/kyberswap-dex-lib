package lazy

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
	plain "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/plain"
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

var _ = pooltrack.RegisterFactoryCE(plain.DexType, NewPoolTracker)

func NewPoolTracker(
	config *shared.Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	lg := logger.WithFields(logger.Fields{
		"dexId":   config.DexID,
		"dexType": plain.DexType,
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

	var staticExtra plain.StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return entity.Pool{}, err
	}

	mainRegistryAddress := t.mainRegistryAddress()
	numTokens := len(p.Tokens)
	d := &rpcData{
		balances:   make([]*uint256.Int, numTokens),
		balancesV1: make([]*uint256.Int, numTokens),
	}

	req := t.ethrpcClient.NewRequest().SetContext(ctx).SetOverrides(overrides).
		SetFrom(shared.AddrDummy) // poolMethodStoredRates behaves differently for tx.origin == 0
	addRPCCalls(func(c *ethrpc.Call, o []any) { req.AddCall(c, o) },
		p.Address, numTokens, staticExtra.LpToken, staticExtra.Oracle, mainRegistryAddress, d)

	if res, err := req.TryBlockAndAggregate(); err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to aggregate call pool data")
		return entity.Pool{}, err
	} else if res.BlockNumber != nil {
		p.BlockNumber = res.BlockNumber.Uint64()
	}

	return buildPoolState(lg, p, d)
}

func (t *PoolTracker) mainRegistryAddress() string {
	if dataSourceAddresses, ok := shared.DataSourceAddresses[t.config.ChainCode]; ok {
		if addr, ok := dataSourceAddresses[shared.CURVE_DATASOURCE_MAIN]; ok {
			return addr
		}
	}
	return ""
}

type rpcData struct {
	initialA, futureA, initialATime, futureATime, swapFee, adminFee, lpSupply *uint256.Int
	oracleRate                                                                *int256.Int
	storedRates, registryRates                                                [shared.MaxTokenCount]*uint256.Int
	balances, balancesV1                                                      []*uint256.Int
}

func addRPCCalls(addFn func(*ethrpc.Call, []any), poolAddress string, numTokens int,
	lpToken, oracle, mainRegistryAddress string, d *rpcData) {
	addFn(&ethrpc.Call{ABI: plain.CurvePlainABI, Target: poolAddress, Method: plain.PoolMethodInitialA}, []any{&d.initialA})
	addFn(&ethrpc.Call{ABI: plain.CurvePlainABI, Target: poolAddress, Method: plain.PoolMethodFutureA}, []any{&d.futureA})
	addFn(&ethrpc.Call{ABI: plain.CurvePlainABI, Target: poolAddress, Method: plain.PoolMethodInitialATime}, []any{&d.initialATime})
	addFn(&ethrpc.Call{ABI: plain.CurvePlainABI, Target: poolAddress, Method: plain.PoolMethodFutureATime}, []any{&d.futureATime})
	addFn(&ethrpc.Call{ABI: plain.CurvePlainABI, Target: poolAddress, Method: plain.PoolMethodFee}, []any{&d.swapFee})
	addFn(&ethrpc.Call{ABI: plain.CurvePlainABI, Target: poolAddress, Method: plain.PoolMethodAdminFee}, []any{&d.adminFee})
	addFn(&ethrpc.Call{ABI: plain.CurvePlainABI, Target: lpToken, Method: shared.ERC20MethodTotalSupply}, []any{&d.lpSupply})
	addFn(&ethrpc.Call{ABI: plain.NumTokenDependedABIs[numTokens], Target: poolAddress, Method: plain.PoolMethodStoredRates}, []any{&d.storedRates})
	if len(oracle) > 0 {
		addFn(&ethrpc.Call{ABI: shared.OracleABI, Target: oracle, Method: plain.PoolMethodLatestAnswer}, []any{&d.oracleRate})
	}
	if mainRegistryAddress != "" {
		addFn(&ethrpc.Call{
			ABI:    shared.MainRegistryABI,
			Target: mainRegistryAddress,
			Method: plain.MainRegistryMethodGetRates,
			Params: []any{common.HexToAddress(poolAddress)},
		}, []any{&d.registryRates})
	}
	for i := range numTokens {
		addFn(&ethrpc.Call{ABI: plain.CurvePlainABI, Target: poolAddress, Method: plain.PoolMethodBalances, Params: []any{uint256.NewInt(uint64(i))}}, []any{&d.balances[i]})
		addFn(&ethrpc.Call{ABI: plain.GetBalances128ABI, Target: poolAddress, Method: plain.PoolMethodBalances, Params: []any{uint256.NewInt(uint64(i))}}, []any{&d.balancesV1[i]})
	}
}

func buildPoolState(lg logger.Logger, p entity.Pool, d *rpcData) (entity.Pool, error) {
	numTokens := len(p.Tokens)
	var extra = plain.Extra{
		InitialA:     d.initialA,
		FutureA:      d.futureA,
		InitialATime: int64(d.initialATime.Uint64()),
		FutureATime:  int64(d.futureATime.Uint64()),
		SwapFee:      d.swapFee,
		AdminFee:     d.adminFee,
	}

	// first check `stored_rates`
	if checkValidCustomRates(&p, d.storedRates) {
		lg.Infof("use custom stored rate %v", d.storedRates)
		updateRateMultipliers(lg, &extra, numTokens, d.storedRates[:numTokens])
	} else if d.oracleRate != nil && d.oracleRate.Sign() != 0 && numTokens == 2 {
		// then check if there is valid answer from oracle (only valid for 2 coins pool)
		lg.Infof("use custom oracle rate %v", d.oracleRate)
		updateRateMultipliers(lg, &extra, 2, []*uint256.Int{big256.TenPow(18), i256.UnsafeToUInt256(d.oracleRate)})
	} else {
		// check rates from main registry
		// `rates` from registry need to be multiplied with Precision first
		for i, token := range p.Tokens {
			if d.registryRates[i] != nil && !d.registryRates[i].IsZero() {
				_, overflow := d.registryRates[i].MulOverflow(d.registryRates[i], big256.TenPow(18-token.Decimals))
				if overflow || token.Decimals > 18 {
					lg.WithFields(logger.Fields{"registryRates": d.registryRates}).Error("invalid stored rates")
					return entity.Pool{}, plain.ErrInvalidStoredRates
				}
			}
		}
		if checkValidCustomRates(&p, d.registryRates) {
			lg.Infof("use custom registry rate %v", d.registryRates)
			updateRateMultipliers(lg, &extra, numTokens, d.registryRates[:numTokens])
		}
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		lg.WithFields(logger.Fields{"error": err}).Error("failed to marshal extra data")
		return entity.Pool{}, err
	}

	var reserves = make(entity.PoolReserves, 0, len(d.balances)+1)
	for i := range d.balances {
		if d.balances[i] != nil {
			reserves = append(reserves, d.balances[i].Dec())
		} else if d.balancesV1[i] != nil {
			reserves = append(reserves, d.balancesV1[i].Dec())
		} else {
			reserves = append(reserves, "0")
		}
	}
	if d.lpSupply == nil {
		return entity.Pool{}, plain.ErrInvalidReserve
	}
	reserves = append(reserves, d.lpSupply.Dec())

	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()
	p.Reserves = reserves

	return p, nil
}

func updateRateMultipliers(lg logger.Logger, extra *plain.Extra, numTokens int,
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
