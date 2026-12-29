package canonic

import (
	"context"
	"fmt"
	"math/big"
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

func (t *PoolTracker) GetNewPoolState(
	ctx context.Context,
	p entity.Pool,
	_ pool.GetNewPoolStateParams,
) (entity.Pool, error) {
	logger.WithFields(logger.Fields{
		"dex_id":       t.config.DexId,
		"pool_address": p.Address,
	}).Info("started getting new pool state")

	p, err := t.getPoolState(ctx, p, nil)
	if err != nil {
		return p, err
	}

	logger.WithFields(logger.Fields{
		"dex_id":       t.config.DexId,
		"pool_address": p.Address,
	}).Info("finished getting new pool state")

	return p, nil
}

func (t *PoolTracker) getPoolState(ctx context.Context, p entity.Pool, blockNumber *big.Int) (entity.Pool, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return p, err
	}

	maobAddr := p.Address

	var (
		midPriceRes struct {
			Price     *uint256.Int
			Precision *uint256.Int
			UpdatedAt *uint256.Int
		}
		takerFeeBI   *uint256.Int
		feeDenom     *uint256.Int
		minQuoteTkr  *uint256.Int
		mktStateBI   *uint256.Int
		stateExpiry  *uint256.Int
		rungDenom    *uint256.Int
		priceSigfigs *uint256.Int
		depth        struct {
			AskRungs   []uint16
			AskVolumes []*uint256.Int
			BidRungs   []uint16
			BidVolumes []*uint256.Int
		}
	)

	req := t.ethrpcClient.NewRequest().SetContext(ctx)
	if blockNumber != nil {
		req.SetBlockNumber(blockNumber)
	}

	req.AddCall(&ethrpc.Call{
		ABI:    maobABI,
		Target: maobAddr,
		Method: maobMethodGetMidPrice,
	}, []any{&midPriceRes})
	req.AddCall(&ethrpc.Call{
		ABI:    maobABI,
		Target: maobAddr,
		Method: maobMethodTakerFee,
	}, []any{&takerFeeBI})
	req.AddCall(&ethrpc.Call{
		ABI:    maobABI,
		Target: maobAddr,
		Method: maobMethodFeeDenom,
	}, []any{&feeDenom})
	req.AddCall(&ethrpc.Call{
		ABI:    maobABI,
		Target: maobAddr,
		Method: maobMethodMinQuoteTaker,
	}, []any{&minQuoteTkr})
	req.AddCall(&ethrpc.Call{
		ABI:    maobABI,
		Target: maobAddr,
		Method: maobMethodMarketState,
	}, []any{&mktStateBI})
	req.AddCall(&ethrpc.Call{
		ABI:    maobABI,
		Target: maobAddr,
		Method: maobMethodStateExpiresAt,
	}, []any{&stateExpiry})
	req.AddCall(&ethrpc.Call{
		ABI:    maobABI,
		Target: maobAddr,
		Method: maobMethodRungDenom,
	}, []any{&rungDenom})
	req.AddCall(&ethrpc.Call{
		ABI:    maobABI,
		Target: maobAddr,
		Method: maobMethodPriceSigfigs,
	}, []any{&priceSigfigs})
	req.AddCall(&ethrpc.Call{
		ABI:    maobABI,
		Target: maobAddr,
		Method: maobMethodGetDepth,
		Params: []any{defaultRungCount},
	}, []any{&depth})

	resp, err := req.TryBlockAndAggregate()
	if err != nil {
		return p, err
	}
	for i, r := range resp.Result {
		if !r {
			return p, fmt.Errorf("canonic tracker: call %d failed for %s", i, maobAddr)
		}
	}

	if resp.BlockNumber != nil {
		p.BlockNumber = resp.BlockNumber.Uint64()
	}

	askVolStrs, totalBase := volumes(depth.AskVolumes)
	bidVolStrs, totalQuote := volumes(depth.BidVolumes)

	extra := Extra{
		MidPrice:       midPriceRes.Price.Dec(),
		MidPrecision:   midPriceRes.Precision.Dec(),
		OracleUpdAt:    midPriceRes.UpdatedAt.Uint64(),
		TakerFee:       uint32(takerFeeBI.Uint64()),
		FeeDenom:       feeDenom.Dec(),
		MinQuoteTaker:  minQuoteTkr.Dec(),
		MarketState:    uint8(mktStateBI.Uint64()),
		StateExpiresAt: stateExpiry.Uint64(),
		RungDenom:      rungDenom.Dec(),
		PriceSigfigs:   priceSigfigs.Dec(),
		AskRungs:       depth.AskRungs,
		AskVolumes:     askVolStrs,
		BidRungs:       depth.BidRungs,
		BidVolumes:     bidVolStrs,
	}

	extraBytes, err := json.Marshal(extra)
	if err != nil {
		return p, err
	}

	p.Extra = string(extraBytes)
	p.Reserves = entity.PoolReserves{totalBase.Dec(), totalQuote.Dec()}
	p.Timestamp = time.Now().Unix()

	return p, nil
}

// volumes returns each volume in decimal and their sum.
func volumes(vols []*uint256.Int) ([]string, *uint256.Int) {
	strs, sum := make([]string, len(vols)), new(uint256.Int)
	for i, v := range vols {
		strs[i] = v.Dec()
		sum.Add(sum, v)
	}
	return strs, sum
}
