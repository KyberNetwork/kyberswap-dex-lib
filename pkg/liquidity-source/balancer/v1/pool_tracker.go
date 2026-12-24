package balancerv1

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	ethrpcClient *ethrpc.Client
}

// ErrPoolRecordsNotRead: a swap fee, balance or weight read failed.
var ErrPoolRecordsNotRead = errors.New("pool records not read")

var _ = pooltrack.RegisterFactoryE(DexType, NewPoolTracker)

func NewPoolTracker(
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		ethrpcClient: ethrpcClient,
	}, nil
}

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	params pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	startTime := time.Now()
	logger.WithFields(logger.Fields{"pool_id": p.Address}).Info("Started getting new pool state")
	defer func() {
		logger.
			WithFields(
				logger.Fields{
					"pool_id":     p.Address,
					"duration_ms": time.Since(startTime).Milliseconds(),
				},
			).
			Info("Finished getting new pool state")
	}()

	poolData, blockNumber, err := t.getPoolData(ctx, p.Address)
	if err != nil {
		return p, err
	}

	p, err = t.updatePool(p, poolData, blockNumber)
	if err != nil {
		return p, err
	}

	return p, nil
}

func (t *PoolTracker) getPoolData(ctx context.Context, address string) (PoolData, *big.Int, error) {
	var (
		tokenAddresses []common.Address
		swapFee        *uint256.Int
		isPublicSwap   bool
	)

	getPoolRequest := t.ethrpcClient.NewRequest().SetContext(ctx)

	getPoolRequest.AddCall(&ethrpc.Call{
		ABI:    bPoolABI,
		Target: address,
		Method: bPoolMethodGetCurrentTokens,
		Params: nil,
	}, []any{&tokenAddresses})
	getPoolRequest.AddCall(&ethrpc.Call{
		ABI:    bPoolABI,
		Target: address,
		Method: bPoolMethodGetSwapFee,
		Params: nil,
	}, []any{&swapFee})
	getPoolRequest.AddCall(&ethrpc.Call{
		ABI:    bPoolABI,
		Target: address,
		Method: bPoolMethodIsPublicSwap,
		Params: nil,
	}, []any{&isPublicSwap})

	resp, err := getPoolRequest.TryBlockAndAggregate()
	if err != nil {
		return PoolData{}, nil, err
	}

	tokensLen := len(tokenAddresses)
	boundList := make([]bool, tokensLen)
	balanceList := make([]*uint256.Int, tokensLen)
	denormList := make([]*uint256.Int, tokensLen)

	getPoolRecordsRequest := t.ethrpcClient.NewRequest().SetContext(ctx).SetBlockNumber(resp.BlockNumber)
	for i, token := range tokenAddresses {
		getPoolRecordsRequest.AddCall(&ethrpc.Call{
			ABI:    bPoolABI,
			Target: address,
			Method: bPoolMethodIsBound,
			Params: []any{token},
		}, []any{&boundList[i]})
		getPoolRecordsRequest.AddCall(&ethrpc.Call{
			ABI:    bPoolABI,
			Target: address,
			Method: bPoolMethodGetBalance,
			Params: []any{token},
		}, []any{&balanceList[i]})
		getPoolRecordsRequest.AddCall(&ethrpc.Call{
			ABI:    bPoolABI,
			Target: address,
			Method: bPoolMethodGetDenormalizedWeight,
			Params: []any{token},
		}, []any{&denormList[i]})
	}

	resp, err = getPoolRecordsRequest.TryBlockAndAggregate()
	if err != nil {
		return PoolData{}, nil, err
	}

	tokens := make([]string, 0, tokensLen)
	records := make(map[string]Record, tokensLen)
	for i, token := range tokenAddresses {
		tokenAddressStr := hexutil.Encode(token[:])
		if balanceList[i] == nil || denormList[i] == nil {
			return PoolData{}, nil, ErrPoolRecordsNotRead
		}

		records[tokenAddressStr] = Record{
			Bound:   boundList[i],
			Balance: balanceList[i],
			Denorm:  denormList[i],
		}
		tokens = append(tokens, tokenAddressStr)
	}

	if swapFee == nil {
		return PoolData{}, nil, ErrPoolRecordsNotRead
	}

	return PoolData{
		Tokens:       tokens,
		SwapFee:      swapFee,
		IsPublicSwap: isPublicSwap,
		Records:      records,
	}, resp.BlockNumber, nil
}

func (t *PoolTracker) updatePool(p entity.Pool, poolData PoolData, blockNumber *big.Int) (entity.Pool, error) {
	extra := PoolExtra{
		Records:    poolData.Records,
		PublicSwap: poolData.IsPublicSwap,
		SwapFee:    poolData.SwapFee,
	}
	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	poolTokens := make([]*entity.PoolToken, 0, len(poolData.Tokens))
	reserves := make([]string, 0, len(poolData.Tokens))
	for _, token := range poolData.Tokens {
		poolTokens = append(poolTokens, &entity.PoolToken{Address: token, Swappable: true})
		reserves = append(reserves, poolData.Records[token].Balance.String())
	}

	p.Tokens = poolTokens
	p.Reserves = reserves
	p.Extra = string(extraBytes)
	p.BlockNumber = blockNumber.Uint64()
	p.Timestamp = time.Now().Unix()

	return p, nil
}
