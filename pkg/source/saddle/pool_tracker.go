package saddle

import (
	"context"
	"slices"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient/gethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE0(DexTypeSaddle, NewPoolTracker)

func NewPoolTracker(cfg *Config, ethrpcClient *ethrpc.Client) *PoolTracker {
	return &PoolTracker{
		config:       cfg,
		ethrpcClient: ethrpcClient,
	}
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
	logger.Infof("[%s] Start getting new state of pool: %v", d.config.DexID, p.Address)

	var (
		lpSupply    *uint256.Int
		paused      bool
		swapStorage SwapStorage
		balances    = make([]*uint256.Int, len(p.Tokens))
	)

	calls := d.ethrpcClient.NewRequest().SetContext(ctx)
	if overrides != nil {
		calls.SetOverrides(overrides)
	}

	for i := range p.Tokens {
		calls.AddCall(&ethrpc.Call{
			ABI:    swapFlashLoanABI,
			Target: p.Address,
			Method: poolMethodGetTokenBalance,
			Params: []any{uint8(i)},
		}, []any{&balances[i]})
	}

	calls.AddCall(&ethrpc.Call{
		ABI:    swapFlashLoanABI,
		Target: p.Address,
		Method: "paused",
		Params: nil,
	}, []any{&paused})

	calls.AddCall(&ethrpc.Call{
		ABI:    swapFlashLoanABI,
		Target: p.Address,
		Method: poolMethodSwapStorage,
		Params: nil,
	}, []any{&swapStorage})

	lpToken := p.GetLpToken()
	calls.AddCall(&ethrpc.Call{
		ABI:    erc20ABI,
		Target: lpToken,
		Method: erc20MethodTotalSupply,
		Params: nil,
	}, []any{&lpSupply})

	resp, err := calls.TryBlockAndAggregate()
	if err != nil {
		logger.WithFields(logger.Fields{
			"poolAddress": p.Address,
			"error":       err,
		}).Errorf("failed to process RPC call")
		return entity.Pool{}, err
	}

	if swapStorage.InitialA == nil || lpSupply == nil || slices.Contains(balances, nil) {
		return entity.Pool{}, errMissingState
	}

	extra := Extra{
		InitialA:     swapStorage.InitialA.String(),
		FutureA:      swapStorage.FutureA.String(),
		InitialATime: int64(swapStorage.InitialATime.Uint64()),
		FutureATime:  int64(swapStorage.FutureATime.Uint64()),
		SwapFee:      swapStorage.SwapFee.String(),
		AdminFee:     swapStorage.AdminFee.String(),
		Paused:       paused,
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		logger.WithFields(logger.Fields{
			"poolAddress": p.Address,
			"error":       err,
		}).Errorf("failed to marshal extra data")
		return entity.Pool{}, err
	}

	reserves := make(entity.PoolReserves, len(balances)+1)
	for i, balance := range balances {
		reserves[i] = balance.String()
	}
	reserves[len(balances)] = lpSupply.String()

	p.Extra = string(extraBytes)
	p.Reserves = reserves
	p.Timestamp = time.Now().Unix()
	p.BlockNumber = resp.BlockNumber.Uint64()

	logger.Infof("[%s] Finish updating state of pool: %v", d.config.DexID, p.Address)

	return p, nil
}
