package iziswap

import (
	"context"
	"math/big"

	"github.com/KyberNetwork/ethrpc"
	"github.com/KyberNetwork/int256"
	"github.com/KyberNetwork/logger"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/iziswap/swap"
)

func getPointDelta(fee int) int {
	return pointDeltas[fee]
}

func (d *PoolTracker) getLiquiditySnapshot(ctx context.Context, pool entity.Pool, poolInfo swap.PoolInfo, blockNumber *big.Int) ([]swap.LiquidityPoint, error) {
	ptRange := d.config.PointRange
	if ptRange <= 0 {
		ptRange = DEFAULT_PT_RANGE
	}
	pointDelta := poolInfo.PointDelta
	leftPoint := poolInfo.CurrentPoint - ptRange
	modl := (leftPoint%pointDelta + pointDelta) % pointDelta
	if modl != 0 {
		leftPoint = leftPoint - modl
	}
	if leftPoint < poolInfo.LeftMostPt {
		leftPoint = poolInfo.LeftMostPt
	}
	rightPoint := poolInfo.CurrentPoint + ptRange
	modr := (rightPoint%pointDelta + pointDelta) % pointDelta
	if modr != 0 {
		rightPoint = rightPoint + pointDelta - modr
	}
	if rightPoint > poolInfo.RightMostPt {
		rightPoint = poolInfo.RightMostPt
	}
	batchLen := SNAPSHOT_BATCH * poolInfo.PointDelta
	liqudityPointLen := (rightPoint - leftPoint) / pointDelta
	liquidityPointData := make([]swap.LiquidityPoint, 0, liqudityPointLen)
	for start := leftPoint; start < rightPoint; start += batchLen {
		end := min(start+batchLen, rightPoint)
		deltaLiquidities := make([]*int256.Int, SNAPSHOT_BATCH)
		rpcRequest := d.ethrpcClient.NewRequest()
		rpcRequest.SetContext(ctx)
		if blockNumber != nil {
			rpcRequest.SetBlockNumber(blockNumber)
		}
		rpcRequest.AddCall(&ethrpc.Call{
			ABI:    iZiSwapPoolABI,
			Target: pool.Address,
			Method: methodGetLiquiditySnapshot,
			Params: []any{start, end},
		}, []any{&deltaLiquidities})
		resp, err := rpcRequest.TryAggregate()
		if err != nil {
			return nil, err
		}
		if !resp.Result[0] {
			logger.Errorf("failed to try multicall with param: %v", resp.Request.Calls[0].Params)
			continue
		}
		for idx, delta := range deltaLiquidities {
			if delta.IsZero() {
				continue
			}
			// todo:
			// we now simply fill liquidity-point-data with non-zero
			//     delta liqudity, which may cause some numerical
			//     error when calling pool_simulator,
			//     due to the fact that 0-deltaLiquidity may also
			//     be an endpoint of a liquidity segment
			// in our future work, we will try a finer way to fill
			// liquidity-point-data which will not cause numerical error
			liquidityPointData = append(
				liquidityPointData,
				swap.LiquidityPoint{
					LiqudityDelta: delta,
					Point:         start + idx*pointDelta,
				},
			)
		}
	}
	return liquidityPointData, nil
}

func (d *PoolTracker) getLimitOrderSnapshot(ctx context.Context, pool entity.Pool, poolInfo swap.PoolInfo, blockNumber *big.Int) ([]swap.LimitOrderPoint, error) {
	ptRange := d.config.PointRange
	if ptRange <= 0 {
		ptRange = DEFAULT_PT_RANGE
	}
	pointDelta := poolInfo.PointDelta
	leftPoint := poolInfo.CurrentPoint - ptRange
	modl := (leftPoint%pointDelta + pointDelta) % pointDelta
	if modl != 0 {
		leftPoint = leftPoint - modl
	}
	if leftPoint < poolInfo.LeftMostPt {
		leftPoint = poolInfo.LeftMostPt
	}
	rightPoint := poolInfo.CurrentPoint + ptRange
	modr := (rightPoint%pointDelta + pointDelta) % pointDelta
	if modr != 0 {
		rightPoint = rightPoint + pointDelta - modr
	}
	if rightPoint > poolInfo.RightMostPt {
		rightPoint = poolInfo.RightMostPt
	}
	batchLen := SNAPSHOT_BATCH * poolInfo.PointDelta
	limitOrderPointLen := (rightPoint - leftPoint) / pointDelta
	limitOrderPointData := make([]swap.LimitOrderPoint, 0, limitOrderPointLen)
	for start := leftPoint; start < rightPoint; start += batchLen {
		end := min(start+batchLen, rightPoint)
		limitOrderDataRaw := make([]LimitOrder, SNAPSHOT_BATCH)
		rpcRequest := d.ethrpcClient.NewRequest()
		rpcRequest.SetContext(ctx)
		if blockNumber != nil {
			rpcRequest.SetBlockNumber(blockNumber)
		}
		rpcRequest.AddCall(&ethrpc.Call{
			ABI:    iZiSwapPoolABI,
			Target: pool.Address,
			Method: methodGetLimitOrderSnapshot,
			Params: []any{start, end},
		}, []any{&limitOrderDataRaw})
		resp, err := rpcRequest.TryAggregate()
		if err != nil {
			return nil, err
		}
		if !resp.Result[0] {
			logger.Errorf("failed to try multicall with param: %v", resp.Request.Calls[0].Params)
			continue
		}
		for idx, limitOrder := range limitOrderDataRaw {
			if limitOrder.SellingX.IsZero() && limitOrder.SellingY.IsZero() {
				continue
			}
			limitOrderPointData = append(
				limitOrderPointData,
				swap.LimitOrderPoint{
					SellingX: limitOrder.SellingX,
					SellingY: limitOrder.SellingY,
					Point:    start + idx*pointDelta,
				},
			)
		}
	}
	return limitOrderPointData, nil
}
