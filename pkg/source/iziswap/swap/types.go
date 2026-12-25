package swap

import (
	"github.com/holiman/uint256"
)

type SwapResult struct {
	AmountX       *uint256.Int
	AmountY       *uint256.Int
	CurrentPoint  int
	Liquidity     *uint256.Int
	LiquidityX    *uint256.Int
	CrossedPoints int64
}

// PoolInfo is the persisted form of the pool.
type PoolInfo = PoolInfoU256

type PoolInfoU256 struct {
	CurrentPoint int
	PointDelta   int
	LeftMostPt   int
	RightMostPt  int
	Fee          int
	Liquidity    *uint256.Int
	LiquidityX   *uint256.Int
	Liquidities  []LiquidityPointU256
	LimitOrders  []LimitOrderPointU256
}
