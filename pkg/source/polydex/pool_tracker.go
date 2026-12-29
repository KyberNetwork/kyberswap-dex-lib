package polydex

import (
	"context"
	"errors"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	pooltrack "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool/tracker"
)

type PoolTracker struct {
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryE(DexTypePolydex, NewPoolTracker)

func NewPoolTracker(
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		ethrpcClient: ethrpcClient,
	}, nil
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	log := logger.WithFields(logger.Fields{
		"liquiditySource": DexTypePolydex,
		"poolAddress":     p.Address,
	})
	log.Infof("Start getting new state of pool: %v", p.Address)

	rpcRequest := d.ethrpcClient.NewRequest().SetContext(ctx)

	var reserves Reserves
	var swapFee uint32

	rpcRequest.AddCall(&ethrpc.Call{
		ABI:    pairABI,
		Target: p.Address,
		Method: pairMethodGetReserves,
		Params: nil,
	}, []any{&reserves})

	rpcRequest.AddCall(&ethrpc.Call{
		ABI:    pairABI,
		Target: p.Address,
		Method: pairMethodGetSwapFee,
		Params: nil,
	}, []any{&swapFee})

	resp, err := rpcRequest.TryBlockAndAggregate()
	if err != nil {
		log.Errorf("failed to process tryAggregate for pool: %v, err: %v", p.Address, err)
		return entity.Pool{}, err
	}
	p.BlockNumber = resp.BlockNumber.Uint64()

	p.Timestamp = time.Now().Unix()
	if reserves.Reserve0 == nil || reserves.Reserve1 == nil {
		return entity.Pool{}, errors.New("failed to read reserves")
	}
	p.Reserves = entity.PoolReserves{
		reserves.Reserve0.String(),
		reserves.Reserve1.String(),
	}
	p.SwapFee = float64(swapFee) / bps

	log.Infof("Finish getting new state of pool: %v", p.Address)

	return p, nil
}
