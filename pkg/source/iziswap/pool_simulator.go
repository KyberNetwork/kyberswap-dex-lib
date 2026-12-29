package iziswap

import (
	"strings"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/iziswap/swap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	PoolInfo swap.PoolInfoU256
}

var _ = pool.RegisterFactory0(DexTypeiZiSwap, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra ExtraU256
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	} else if extra.LimitOrders == nil {
		return nil, ErrLimitOrderNil
	} else if extra.Liquidities == nil {
		return nil, ErrLiquidityNil
	} else if len(entityPool.Reserves) != 2 {
		return nil, ErrInvalidReservesLength
	} else if len(entityPool.Tokens) != 2 {
		return nil, ErrInvalidTokensLength
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(entityPool.Address)
	sim.Info.Tokens = []string{entityPool.Tokens[0].Address, entityPool.Tokens[1].Address}

	return &PoolSimulator{
		Sim:      sim,
		PoolInfo: extra,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenIn, tokenOut := tokenAmountIn.Token, param.TokenOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 || tokenInIndex == tokenOutIndex {
		return nil, ErrInvalidToken
	}

	x2y := tokenIn < tokenOut
	ptLimit := p.PoolInfo.CurrentPoint // TODO: not limit swap-range in the future or give a way to modify it
	swapFn := swap.SwapX2Y
	if x2y {
		ptLimit -= SIMULATOR_PT_RANGE
	} else {
		ptLimit += SIMULATOR_PT_RANGE
		swapFn = swap.SwapY2X
	}

	ret, err := swapFn(&tokenAmountIn.Amount, ptLimit, p.PoolInfo)
	if err != nil {
		return nil, err
	}

	amountOut := ret.AmountX
	if x2y {
		amountOut = ret.AmountY
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *amountOut,
		},
		Gas: gasBase + gasPerCrossedLiqPt*ret.CrossedPoints,
		SwapInfo: iZiSwapInfo{
			nextPoint:      ret.CurrentPoint,
			nextLiquidity:  ret.Liquidity,
			nextLiquidityX: ret.LiquidityX,
		},
	}, nil
}

func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenAmountOut := param.TokenAmountOut
	tokenIn, tokenOut := param.TokenIn, tokenAmountOut.Token
	amountIn, filled, ret, err := p.swapExactOut(tokenIn, tokenOut, &tokenAmountOut.Amount)
	if err != nil {
		return nil, err
	}

	remaining := &pool.TokenAmt{Token: tokenOut}
	// rounding can deliver more than asked: then nothing remains
	if tokenAmountOut.Amount.Gt(filled) {
		remaining.Amount.Sub(&tokenAmountOut.Amount, filled)
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{
			Token:  tokenIn,
			Amount: *amountIn,
		},
		RemainingTokenAmountOut: remaining,
		Gas:                     gasBase + gasPerCrossedLiqPt*ret.CrossedPoints,
		SwapInfo: iZiSwapInfo{
			nextPoint:      ret.CurrentPoint,
			nextLiquidity:  ret.Liquidity,
			nextLiquidityX: ret.LiquidityX,
		},
	}, nil
}

// swapExactOut returns the input the swap for desired takes and the output it delivers, which can exceed desired
// by rounding.
func (p *PoolSimulator) swapExactOut(tokenIn, tokenOut string, desired *uint256.Int) (amountIn, filled *uint256.Int,
	ret swap.SwapResult, err error) {
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 || tokenInIndex == tokenOutIndex {
		return nil, nil, ret, ErrInvalidToken
	}

	x2y := tokenIn < tokenOut
	ptLimit := p.PoolInfo.CurrentPoint // TODO: not limit swap-range in the future or give a way to modify it
	swapFn := swap.SwapX2YDesireY
	if x2y {
		ptLimit -= SIMULATOR_PT_RANGE
	} else {
		ptLimit += SIMULATOR_PT_RANGE
		swapFn = swap.SwapY2XDesireX
	}

	// the swap consumes the amount it is given
	ret, err = swapFn(new(uint256.Int).Set(desired), ptLimit, p.PoolInfo)
	if err != nil {
		return nil, nil, ret, err
	}
	if x2y {
		return ret.AmountX, ret.AmountY, ret, nil
	}
	return ret.AmountY, ret.AmountX, ret, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.PoolInfo.Liquidity = p.PoolInfo.Liquidity.Clone()
	cloned.PoolInfo.LiquidityX = p.PoolInfo.LiquidityX.Clone()
	return &cloned
}

// UpdateState updates pool state
// we should notice that,
// unlike liquidity distribution,
// limit orders may change more frequently, and often changed after each exchange
// (if any limit order is dealt during that exchange)
//
// the function `UpdateState` which only change
// `currentPoint`, `liquidity` and `liquidityX` on currentPoint
// is not enough to trace actual limit order distribution on the pool in time,
// since then we may get inaccurate value of `amountOut` in `CalcAmtOut` if there
// exists too many limit orders (especially around current point) on that pool
//
// that means, if there exists some limit orders around the current point of a pool
// and we still want to get the value of `amountOut` as accurate as possible, we need
// to call pool_tracker of that pool more frequently to update limit order distribution in time
func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	si, ok := params.SwapInfo.(iZiSwapInfo)
	if !ok {
		logger.Warn("failed to UpdateState for UniV3 pool, wrong swapInfo type")
		return
	}
	p.PoolInfo.CurrentPoint = si.nextPoint
	p.PoolInfo.Liquidity = si.nextLiquidity
	p.PoolInfo.LiquidityX = si.nextLiquidityX
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	limitPoint := p.PoolInfo.CurrentPoint
	if tokenIn < tokenOut {
		limitPoint -= SIMULATOR_PT_RANGE
	} else {
		limitPoint += SIMULATOR_PT_RANGE
	}
	return Meta{LimitPoint: limitPoint, BlockNumber: p.Info.BlockNumber}
}
