package deltaswapv1

import (
	"fmt"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	feePrecision *uint256.Int

	tradeLiquidityEMA        *uint256.Int
	liquidityEMA             *uint256.Int
	lastLiquidityBlockNumber uint64
	lastTradeLiquiditySum    *uint256.Int
	lastTradeBlockNumber     uint64
	dsFee                    *uint256.Int
	dsFeeThreshold           *uint256.Int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:                      sim,
		dsFee:                    uint256.NewInt(uint64(extra.DsFee)),
		dsFeeThreshold:           uint256.NewInt(uint64(extra.DsFeeThreshold)),
		liquidityEMA:             extra.LiquidityEMA,
		lastLiquidityBlockNumber: extra.LastLiquidityBlockNumber,
		tradeLiquidityEMA:        extra.TradeLiquidityEMA,
		lastTradeLiquiditySum:    extra.LastTradeLiquiditySum,
		lastTradeBlockNumber:     extra.LastTradeBlockNumber,

		feePrecision: Number_1000,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	var (
		tokenAmountIn = param.TokenAmountIn
		tokenOut      = param.TokenOut
	)
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, uniswapv2.ErrInvalidToken
	}

	amountIn := &tokenAmountIn.Amount

	if amountIn.Sign() <= 0 {
		return nil, uniswapv2.ErrInsufficientInputAmount
	}

	reserveIn, reserveOut := &s.Info.Reserves[indexIn], &s.Info.Reserves[indexOut]

	if reserveIn.Sign() <= 0 || reserveOut.Sign() <= 0 {
		return nil, uniswapv2.ErrInsufficientLiquidity
	}

	tradeLiquidity, fee, err := s.calcPairTradingFee(amountIn, reserveIn, reserveOut)
	if err != nil {
		return nil, err
	}

	amountOut := s.getAmountOut(amountIn, reserveIn, reserveOut, fee)
	if !amountOut.Lt(reserveOut) {
		return nil, uniswapv2.ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *amountOut},
		Gas:            defaultGas,
		SwapInfo: SwapInfo{
			Fee:            uint32(fee.Uint64()),
			FeePrecision:   uint32(s.feePrecision.Uint64()),
			TradeLiquidity: tradeLiquidity,
		},
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	var (
		tokenAmountOut = param.TokenAmountOut
		tokenIn        = param.TokenIn
	)
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, uniswapv2.ErrInvalidToken
	}

	amountOut := &tokenAmountOut.Amount

	if amountOut.Sign() <= 0 {
		return nil, uniswapv2.ErrInsufficientOutputAmount
	}

	reserveIn, reserveOut := &s.Info.Reserves[indexIn], &s.Info.Reserves[indexOut]

	if reserveIn.Sign() <= 0 || reserveOut.Sign() <= 0 {
		return nil, uniswapv2.ErrInsufficientLiquidity
	}

	if !amountOut.Lt(reserveOut) {
		return nil, uniswapv2.ErrInsufficientLiquidity
	}

	var fee, amountIn, tradeLiquidity uint256.Int
	fee.Set(u256.U3)

	// Just a safe limit; with dsFeeThreshold=0, loop runs at most 2 times (once for dsFee=3)
	maxIterations := 500
	iterations := 0
	for {
		if iterations >= maxIterations {
			return nil, ErrMaxIterations
		}
		iterations++

		newAmountIn, err := s.getAmountIn(amountOut, reserveIn, reserveOut, &fee)
		if err != nil {
			return nil, err
		}

		newTradeLiquidity, newFee, err := s.calcPairTradingFee(newAmountIn, reserveIn, reserveOut)
		if err != nil {
			return nil, err
		}

		if fee.Cmp(newFee) == 0 {
			tradeLiquidity.Set(newTradeLiquidity)
			amountIn.Set(newAmountIn)
			break
		}
		fee.Set(newFee)
	}

	var balanceInAdjusted, balanceOutAdjusted uint256.Int
	balanceInAdjusted.Add(reserveIn, &amountIn).
		Mul(&balanceInAdjusted, s.feePrecision).
		Sub(&balanceInAdjusted, new(uint256.Int).Mul(&amountIn, &fee))

	balanceOutAdjusted.Sub(reserveOut, amountOut).
		Mul(&balanceOutAdjusted, s.feePrecision)

	var kBefore, kAfter uint256.Int
	kBefore.Mul(reserveIn, reserveOut).Mul(&kBefore, s.feePrecision).Mul(&kBefore, s.feePrecision)
	kAfter.Mul(&balanceInAdjusted, &balanceOutAdjusted)

	if kAfter.Cmp(&kBefore) < 0 {
		return nil, uniswapv2.ErrInvalidK
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: s.Info.Tokens[indexIn], Amount: amountIn},
		Gas:           defaultGas,
		SwapInfo: SwapInfo{
			Fee:            uint32(fee.Uint64()),
			FeePrecision:   uint32(s.feePrecision.Uint64()),
			TradeLiquidity: &tradeLiquidity,
		},
	}, nil
}

// CloneState returns nil: the pool has never been cloneable.
func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	reserveIn, reserveOut := &s.Info.Reserves[indexIn], &s.Info.Reserves[indexOut]
	reserveIn.Add(reserveIn, &params.TokenAmountIn.Amount)
	// amountOut < reserveOut: both quotes refuse any output that is not.
	reserveOut.Sub(reserveOut, &params.TokenAmountOut.Amount)

	s._updateLiquidityTradedEMA(params.SwapInfo.(SwapInfo).TradeLiquidity)

	blockNumber := s.Info.BlockNumber
	if blockNumber != s.lastLiquidityBlockNumber {
		var temp uint256.Int // uint112 reserves, so the product fits
		temp.Sqrt(temp.Mul(reserveIn, reserveOut))
		s.liquidityEMA = calcEMA(&temp, s.liquidityEMA, uint256.NewInt(max(blockNumber-s.lastLiquidityBlockNumber, 10)))
		s.lastLiquidityBlockNumber = blockNumber
	}
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return pool.MetaInfo{BlockNumber: s.Info.BlockNumber}
}

func (s *PoolSimulator) getAmountOut(amountIn, reserveIn, reserveOut, fee *uint256.Int) *uint256.Int {
	var amountInWithFee, numerator, denominator uint256.Int

	amountInWithFee.Sub(s.feePrecision, fee).Mul(amountIn, &amountInWithFee)
	numerator.Mul(&amountInWithFee, reserveOut)
	denominator.Mul(reserveIn, s.feePrecision).Add(&denominator, &amountInWithFee)

	return numerator.Div(&numerator, &denominator)
}

func (s *PoolSimulator) getAmountIn(amountOut, reserveIn, reserveOut, fee *uint256.Int) (amountIn *uint256.Int, err error) {
	defer func() {
		if r := recover(); r != nil {
			if recoveredError, ok := r.(error); ok {
				err = recoveredError
			} else {
				err = fmt.Errorf("unexpected panic: %v", r)
			}
		}
	}()

	numerator := uniswapv2.SafeMul(
		uniswapv2.SafeMul(reserveIn, amountOut),
		s.feePrecision,
	)
	denominator := uniswapv2.SafeMul(
		uniswapv2.SafeSub(reserveOut, amountOut),
		uniswapv2.SafeSub(s.feePrecision, fee),
	)

	return uniswapv2.SafeAdd(new(uint256.Int).Div(numerator, denominator), u256.U1), nil
}

func (s *PoolSimulator) calcPairTradingFee(amountIn, reserveIn, reserveOut *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	tradeLiquidity := calcTradeLiquidity(amountIn, u256.U0, reserveIn, reserveOut)
	if !tradeLiquidity.Gt(u256.U0) {
		return nil, nil, ErrZeroTradeLiquidity
	}

	return tradeLiquidity, s.estimateTradingFee(tradeLiquidity), nil
}

func (s *PoolSimulator) estimateTradingFee(tradeLiquidity *uint256.Int) *uint256.Int {
	_tradeLiquidityEMA, _, _ := s._getTradeLiquidityEMA(tradeLiquidity, s.Info.BlockNumber)
	return s.calcTradingFee(tradeLiquidity, _tradeLiquidityEMA, s.liquidityEMA)
}

func (s *PoolSimulator) calcTradingFee(tradeLiquidity, lastLiquidityTradedEMA, lastLiquidityEMA *uint256.Int) *uint256.Int {
	var threshold uint256.Int
	threshold.Mul(lastLiquidityEMA, s.dsFeeThreshold).Div(&threshold, Number_1000)
	// if trade >= threshold, charge fee
	if (Max(tradeLiquidity, lastLiquidityTradedEMA)).Gt(&threshold) {
		return s.dsFee
	}

	return u256.U0
}

func (s *PoolSimulator) _getTradeLiquidityEMA(
	tradeLiquidity *uint256.Int, blockNumber uint64,
) (*uint256.Int, *uint256.Int, *uint256.Int) {
	blockDiff := blockNumber - s.lastTradeBlockNumber
	tradeLiquiditySum := s._getLastTradeLiquiditySum(tradeLiquidity, blockDiff)
	lastTradeLiquidityEMA := s._getLastTradeLiquidityEMA(blockDiff)

	_tradeLiquidityEMA := calcEMA(tradeLiquiditySum, lastTradeLiquidityEMA, Number_20)

	return _tradeLiquidityEMA, lastTradeLiquidityEMA, tradeLiquiditySum
}

func (s *PoolSimulator) _getLastTradeLiquiditySum(tradeLiquidity *uint256.Int, blockDiff uint64) *uint256.Int {
	if blockDiff > 0 {
		return tradeLiquidity
	}
	return new(uint256.Int).Add(s.lastTradeLiquiditySum, tradeLiquidity)
}

func (s *PoolSimulator) _getLastTradeLiquidityEMA(blockDiff uint64) *uint256.Int {
	if blockDiff > 50 {
		return u256.U0
	}
	return s.tradeLiquidityEMA
}

func (s *PoolSimulator) _updateLiquidityTradedEMA(tradeLiquidity *uint256.Int) {
	_tradeLiquidityEMA, _, tradeLiquiditySum := s._getTradeLiquidityEMA(tradeLiquidity, s.Info.BlockNumber)
	s.lastTradeLiquiditySum = tradeLiquiditySum
	s.tradeLiquidityEMA = _tradeLiquidityEMA

	if s.lastTradeBlockNumber != s.Info.BlockNumber {
		s.lastTradeBlockNumber = s.Info.BlockNumber
	}
}

func calcSingleSideLiquidity(amount, reserve0, reserve1 *uint256.Int) *uint256.Int {
	var amount0, amount1 uint256.Int
	amount0.Set(amount).Div(&amount0, u256.U2)
	amount1.Set(&amount0).Mul(&amount1, reserve1).Div(&amount1, reserve0)
	return amount0.Mul(&amount0, &amount1).Sqrt(&amount0)
}

func calcTradeLiquidity(amount0, amount1, reserve0, reserve1 *uint256.Int) *uint256.Int {
	return Max(
		calcSingleSideLiquidity(amount0, reserve0, reserve1),
		calcSingleSideLiquidity(amount1, reserve1, reserve0),
	)
}

func calcEMA(last, emaLast, emaWeight *uint256.Int) *uint256.Int {
	if emaLast.IsZero() {
		return last
	}

	var weight, result, temp uint256.Int
	weight.SetUint64(min(100, emaWeight.Uint64()))

	result.Mul(last, &weight).Div(&result, u256.U100)
	temp.Sub(u256.U100, &weight).Mul(emaLast, &temp).Div(&temp, u256.U100)
	result.Add(&result, &temp)

	return &result
}
