package nerve

import (
	"context"
	"fmt"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	config       *Config
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryCE(DexTypeNerve, NewPoolTracker)

func NewPoolTracker(
	cfg *Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		config:       cfg,
		ethrpcClient: ethrpcClient,
	}, nil
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	log := logger.WithFields(logger.Fields{
		"liquiditySource": DexTypeNerve,
		"poolAddress":     p.Address,
	})
	log.Infof("Start getting new state of pool")

	var swapStorage SwapStorage

	getSwapStorageRequest := d.ethrpcClient.NewRequest().SetContext(ctx)

	getSwapStorageRequest.AddCall(&ethrpc.Call{
		ABI:    swapABI,
		Target: p.Address,
		Method: methodGetSwapStorage,
		Params: nil,
	}, []any{&swapStorage})

	resp, err := getSwapStorageRequest.Aggregate()
	if err != nil {
		log.Errorf("failed to get swap storage, err: %v", err)
		return entity.Pool{}, err
	}

	extra := Extra{
		InitialA:           swapStorage.InitialA.String(),
		FutureA:            swapStorage.FutureA.String(),
		InitialATime:       int64(swapStorage.InitialATime.Uint64()),
		FutureATime:        int64(swapStorage.FutureATime.Uint64()),
		SwapFee:            swapStorage.SwapFee.String(),
		AdminFee:           swapStorage.AdminFee.String(),
		DefaultWithdrawFee: swapStorage.DefaultWithdrawFee.String(),
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		log.Errorf("failed to marshal extra data, err: %v", err)
		return entity.Pool{}, err
	}

	lpToken := swapStorage.LpToken.Hex()

	if len(lpToken) == 0 {
		err := fmt.Errorf("couldnt get lp token")
		log.Errorf(err.Error())
		return entity.Pool{}, err
	}

	balances := make([]*uint256.Int, len(p.Tokens))
	for i := range balances {
		balances[i] = new(uint256.Int)
	}
	var totalSupply *uint256.Int

	rpcRequest := d.ethrpcClient.NewRequest().SetContext(ctx)
	if resp.BlockNumber != nil {
		rpcRequest.SetBlockNumber(resp.BlockNumber)
	}

	for i := range p.Tokens {
		rpcRequest.AddCall(&ethrpc.Call{
			ABI:    swapABI,
			Target: p.Address,
			Method: methodGetTokenBalance,
			Params: []any{uint8(i)},
		}, []any{&balances[i]})
	}
	// add totalSupply to reserves to maintain the old logic, will check logic (other part) why we need to add totalSupply
	rpcRequest.AddCall(&ethrpc.Call{
		ABI:    erc20ABI,
		Target: lpToken,
		Method: methodGetTotalSupply,
		Params: nil,
	}, []any{&totalSupply})

	reserveResp, err := rpcRequest.TryAggregate()
	if err != nil {
		log.Errorf("failed to get reserve, err: %v", err)
		return entity.Pool{}, err
	}

	if totalSupply == nil {
		return entity.Pool{}, fmt.Errorf("failed to get total supply of %s", lpToken)
	}

	reserves := entity.PoolReserves{}
	for _, balance := range balances {
		reserves = append(reserves, balance.String())
	}
	reserves = append(reserves, totalSupply.String())

	p.Extra = string(extraBytes)
	p.Reserves = reserves
	p.TotalSupply = totalSupply.String()
	p.Timestamp = time.Now().Unix()
	if reserveResp.BlockNumber != nil {
		p.BlockNumber = reserveResp.BlockNumber.Uint64()
	} else if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}

	log.Infof("Finish getting new state")

	return p, nil
}
