package pandafun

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
	ethrpcClient *ethrpc.Client
}

var _ = pooltrack.RegisterFactoryE0(DexType, NewPoolTracker)

func NewPoolTracker(
	ethrpcClient *ethrpc.Client,
) *PoolTracker {
	return &PoolTracker{
		ethrpcClient: ethrpcClient,
	}
}
func (d *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	logger.WithFields(logger.Fields{
		"address": p.Address,
	}).Debugf("[%s] Start getting new state of pool", p.Type)

	var (
		graduated                  bool
		minTradeSize               *uint256.Int
		amountInBuyRemainingTokens *uint256.Int
		liquidity                  *uint256.Int
		poolFees                   PoolFees
		sqrtPa                     *uint256.Int
		sqrtPb                     *uint256.Int
		baseReserve                *uint256.Int
		pandaReserve               *uint256.Int
	)

	poolABI, _ := PoolContractMetaData.GetAbi()
	calls := d.ethrpcClient.NewRequest().SetContext(ctx)
	calls.AddCall(&ethrpc.Call{
		ABI:    *poolABI,
		Target: p.Address,
		Method: "graduated",
		Params: nil,
	}, []any{&graduated})
	calls.AddCall(&ethrpc.Call{
		ABI:    *poolABI,
		Target: p.Address,
		Method: "minTradeSize",
		Params: nil,
	}, []any{&minTradeSize})
	calls.AddCall(&ethrpc.Call{
		ABI:    *poolABI,
		Target: p.Address,
		Method: "getAmountInBuyRemainingTokens",
		Params: nil,
	}, []any{&amountInBuyRemainingTokens})
	calls.AddCall(&ethrpc.Call{
		ABI:    *poolABI,
		Target: p.Address,
		Method: "liquidity",
		Params: nil,
	}, []any{&liquidity})
	calls.AddCall(&ethrpc.Call{
		ABI:    *poolABI,
		Target: p.Address,
		Method: "poolFees",
		Params: nil,
	}, []any{&poolFees})
	calls.AddCall(&ethrpc.Call{
		ABI:    *poolABI,
		Target: p.Address,
		Method: "sqrtPa",
		Params: nil,
	}, []any{&sqrtPa})
	calls.AddCall(&ethrpc.Call{
		ABI:    *poolABI,
		Target: p.Address,
		Method: "sqrtPb",
		Params: nil,
	}, []any{&sqrtPb})
	calls.AddCall(&ethrpc.Call{
		ABI:    *poolABI,
		Target: p.Address,
		Method: "baseReserve",
		Params: nil,
	}, []any{&baseReserve})
	calls.AddCall(&ethrpc.Call{
		ABI:    *poolABI,
		Target: p.Address,
		Method: "pandaReserve",
		Params: nil,
	}, []any{&pandaReserve})

	resp, err := calls.Aggregate()
	if err != nil {
		logger.WithFields(logger.Fields{
			"address": p.Address,
			"error":   err,
		}).Errorf("failed to get state of the pool")
		return entity.Pool{}, err
	}
	if resp != nil && resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}

	extraBytes, err := json.Marshal(Extra{
		Graduated:                  graduated,
		MinTradeSize:               minTradeSize,
		AmountInBuyRemainingTokens: amountInBuyRemainingTokens,
		Liquidity:                  liquidity,
		BuyFee:                     uint256.NewInt(uint64(poolFees.BuyFee)),
		SellFee:                    uint256.NewInt(uint64(poolFees.SellFee)),
		SqrtPa:                     sqrtPa,
		SqrtPb:                     sqrtPb,
	})
	if err != nil {
		logger.WithFields(logger.Fields{
			"address": p.Address,
			"error":   err,
		}).Errorf("failed to marshal extra data")

		return entity.Pool{}, err
	}

	p.Reserves = entity.PoolReserves{baseReserve.Dec(), pandaReserve.Dec()}
	p.Extra = string(extraBytes)
	p.Timestamp = time.Now().Unix()

	logger.WithFields(logger.Fields{
		"address": p.Address,
	}).Debugf("[%s] Finish getting new state of pool", p.Type)

	return p, nil
}
