package integral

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
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexTypeIntegral, NewPoolTracker)

func NewPoolTracker(
	config *Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}, nil
}

func (u *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	return u.getNewPoolState(ctx, p, params, nil)
}

func (u *PoolTracker) GetNewPoolStateWithOverrides(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateWithOverridesParams,
) (entity.Pool, error) {
	return u.getNewPoolState(ctx, p, pool.GetNewPoolStateParams{Logs: params.Logs}, params.Overrides)
}

func (u *PoolTracker) getNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
	overrides map[common.Address]gethclient.OverrideAccount,
) (entity.Pool, error) {
	logger.Infof("%s: Start getting new state of pool (address: %s)", u.config.DexID, p.Address)

	var (
		poolState PoolState

		token0LimitMaxMultiplier *uint256.Int
		token1LimitMaxMultiplier *uint256.Int

		token0 = common.HexToAddress(p.Tokens[0].Address)
		token1 = common.HexToAddress(p.Tokens[1].Address)

		isPairEnabled bool

		pairInfo         PriceByPair
		invertedPairInfo PriceByPair
	)

	rpcRequest := u.ethrpcClient.NewRequest().SetContext(ctx)
	if overrides != nil {
		rpcRequest.SetOverrides(overrides)
	}
	rpcRequest.AddCall(&ethrpc.Call{
		ABI:    relayerABI,
		Target: u.config.RelayerAddress,
		Method: relayerIsPairEnabledMethod,
		Params: []any{common.HexToAddress(p.Address)},
	}, []any{&isPairEnabled})

	resp, err := rpcRequest.Aggregate()
	if err != nil {
		logger.Errorf("%s: failed to fetch basic pool data (address: %s, error: %v)", u.config.DexID, p.Address, err)
		return p, err
	}
	if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
		rpcRequest.SetBlockNumber(resp.BlockNumber)
	}

	if !isPairEnabled {
		var extra Extra
		_ = json.Unmarshal([]byte(p.Extra), &extra)

		extra.IsEnabled = false
		extraBytes, err := json.Marshal(extra)
		if err != nil {
			logger.Errorf("%s: failed to marshal extra data for disabled pool (address: %s, error: %v)", u.config.DexID, p.Address, err)
			return entity.Pool{}, err
		}

		p.Extra = string(extraBytes)
		p.Timestamp = time.Now().Unix()
		p.Reserves = []string{"0", "0"}

		return p, nil
	}

	rpcRequest.SetRequireSuccess(true).
		AddCall(&ethrpc.Call{
			ABI:    relayerABI,
			Target: u.config.RelayerAddress,
			Method: relayerGetPoolStateMethod,
			Params: []any{token0, token1},
		}, []any{&poolState}).
		AddCall(&ethrpc.Call{
			ABI:    relayerABI,
			Target: u.config.RelayerAddress,
			Method: relayerGetTokenLimitMaxMultiplierMethod,
			Params: []any{token0},
		}, []any{&token0LimitMaxMultiplier}).
		AddCall(&ethrpc.Call{
			ABI:    relayerABI,
			Target: u.config.RelayerAddress,
			Method: relayerGetTokenLimitMaxMultiplierMethod,
			Params: []any{token1},
		}, []any{&token1LimitMaxMultiplier}).
		AddCall(&ethrpc.Call{
			ABI:    relayerABI,
			Target: u.config.RelayerAddress,
			Method: relayerGetPairByAddressMethod,
			Params: []any{common.HexToAddress(p.Address), false}, // get price when swap X -> Y
		}, []any{&pairInfo}).
		AddCall(&ethrpc.Call{
			ABI:    relayerABI,
			Target: u.config.RelayerAddress,
			Method: relayerGetPairByAddressMethod,
			Params: []any{common.HexToAddress(p.Address), true}, // get price when swap Y -> X
		}, []any{&invertedPairInfo})

	if resp, err := rpcRequest.TryBlockAndAggregate(); err != nil {
		logger.Errorf("%s: failed to fetch decimals data (address: %s, error: %v)", u.config.DexID, p.Address, err)
		return p, err
	} else if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}

	extra := Extra{
		RelayerAddress:           u.config.RelayerAddress,
		IsEnabled:                isPairEnabled,
		SwapFee:                  poolState.Fee,
		Price:                    pairInfo.Price,
		InvertedPrice:            invertedPairInfo.Price,
		Token0LimitMin:           poolState.LimitMin0,
		Token1LimitMin:           poolState.LimitMin1,
		Token0LimitMaxMultiplier: token0LimitMaxMultiplier,
		Token1LimitMaxMultiplier: token1LimitMaxMultiplier,
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		logger.Errorf("%s: failed to marshal extra data (address: %s, error: %v)", u.config.DexID, p.Address, err)
		return p, err
	}

	if poolState.LimitMax0 != nil && poolState.LimitMax1 != nil {
		p.Reserves = []string{
			big256.MulDivDown(new(uint256.Int), poolState.LimitMax0, token0LimitMaxMultiplier, big256.BONE).Dec(),
			big256.MulDivDown(new(uint256.Int), poolState.LimitMax1, token1LimitMaxMultiplier, big256.BONE).Dec(),
		}
	} else {
		p.Reserves = []string{"0", "0"}
	}

	p.Timestamp = time.Now().Unix()
	p.Extra = string(extraBytes)

	fee := poolState.Fee.Float64()
	p.SwapFee = fee / precision.Float64()

	logger.Infof("%s: Pool state updated successfully (address: %s)", u.config.DexID, p.Address)

	return p, nil
}
