package brownfi

import (
	"context"
	"time"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/logger"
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

var _ = pooltrack.RegisterFactoryCE(DexType, NewPoolTracker)

func NewPoolTracker(
	config *Config,
	ethrpcClient *ethrpc.Client,
) (*PoolTracker, error) {
	return &PoolTracker{
		config:       config,
		ethrpcClient: ethrpcClient,
	}, nil
}

func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	startTime := time.Now()

	logger.WithFields(logger.Fields{"pool_id": p.Address}).Info("Started getting new pool state")

	var reserveData GetReservesResult
	var fee, kappa, oPrice *uint256.Int
	req := d.ethrpcClient.NewRequest().SetContext(ctx)

	req.AddCall(&ethrpc.Call{
		ABI:    brownFiV1PairABI,
		Target: p.Address,
		Method: pairMethodGetReserves,
	}, []any{&reserveData})

	req.AddCall(&ethrpc.Call{
		ABI:    brownFiV1PairABI,
		Target: p.Address,
		Method: "fee",
	}, []any{&fee})

	req.AddCall(&ethrpc.Call{
		ABI:    brownFiV1PairABI,
		Target: p.Address,
		Method: "kappa",
	}, []any{&kappa})

	req.AddCall(&ethrpc.Call{
		ABI:    brownFiV1PairABI,
		Target: p.Address,
		Method: "fetchOraclePrice",
	}, []any{&oPrice})

	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}

	if reserveData.Reserve0 == nil || reserveData.Reserve1 == nil || fee == nil {
		return p, ErrStateUnread
	}
	// A reverting price (or kappa) stores 0, which quotes nothing: keeping the last one would quote it stale.
	if kappa == nil {
		kappa = new(uint256.Int)
	}
	if oPrice == nil {
		oPrice = new(uint256.Int)
	}

	if p.BlockNumber > resp.BlockNumber.Uint64() {
		logger.
			WithFields(
				logger.Fields{
					"pool_id":           p.Address,
					"pool_block_number": p.BlockNumber,
					"data_block_number": resp.BlockNumber.Uint64(),
				},
			).
			Info("skip update: data block number is less than current pool block number")
		return p, nil
	}

	logger.
		WithFields(
			logger.Fields{
				"pool_id":          p.Address,
				"old_reserve":      p.Reserves,
				"new_reserve":      reserveData,
				"old_block_number": p.BlockNumber,
				"new_block_number": resp.BlockNumber.Uint64(),
				"duration_ms":      time.Since(startTime).Milliseconds(),
			},
		).
		Info("Finished getting new pool state")

	extra := Extra{
		Fee:          fee.Uint64(),
		FeePrecision: d.config.FeePrecision,
		Kappa:        kappa.Dec(),
		OPrice:       oPrice.Dec(),
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	p.Reserves = entity.PoolReserves{
		reserveData.Reserve0.Dec(),
		reserveData.Reserve1.Dec(),
	}
	p.Extra = string(extraBytes)
	p.BlockNumber = resp.BlockNumber.Uint64()
	p.Timestamp = time.Now().Unix()

	return p, nil
}
