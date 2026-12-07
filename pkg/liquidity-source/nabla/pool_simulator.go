package nabla

import (
	"math"
	"math/big"
	"slices"
	"time"

	"github.com/KyberNetwork/int256"
	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	i256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/int256"
)

var _ = pool.RegisterFactory(DexType, func(params pool.FactoryParams) (*PoolSimulator, error) {
	return NewPoolSimulatorWith(params.EntityPool, lo.Ternary(params.Opts.StaleCheck, MaxAge, math.MaxInt64))
})

type PoolSimulator struct {
	pool.Pool
	pool.Expiry `msgpack:"-"`
	Extra
	decimals []uint8
}

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	return NewPoolSimulatorWith(ep, math.MaxInt64)
}

// NewPoolSimulatorWith rejects pools whose oracle prices were last read more than maxAge ago.
func NewPoolSimulatorWith(ep entity.Pool, maxAge time.Duration) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if time.Since(time.Unix(extra.PriceTimestamp, 0)) > maxAge {
		return nil, ErrStalePrice
	}

	return &PoolSimulator{
		Expiry: pool.NewExpiry(extra.PriceTimestamp, maxAge),
		Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      lo.Map(ep.Tokens, func(item *entity.PoolToken, _ int) string { return item.Address }),
			Reserves:    lo.Map(ep.Reserves, func(item string, _ int) *big.Int { return bignumber.NewBig(item) }),
			BlockNumber: ep.BlockNumber,
		},
		Extra:    extra,
		decimals: lo.Map(ep.Tokens, func(item *entity.PoolToken, _ int) uint8 { return item.Decimals }),
	}, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	var (
		tokenIn  = params.TokenAmountIn.Token
		tokenOut = params.TokenOut
	)
	idxIn, idxOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if idxIn < 0 || idxOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn := int256.MustFromBig(params.TokenAmountIn.Amount)
	amountOut, swapInfo, err := sell(s.Pools[idxIn], s.Pools[idxOut], amountIn, s.decimals[idxIn], s.decimals[idxOut])
	if err != nil {
		return nil, err
	}

	if amountOut.Gt(s.Pools[idxOut].State.Reserve) {
		return nil, ErrInsufficientReserves
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: amountOut.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: bignumber.ZeroBI,
		},
		SwapInfo: SwapInfo{
			frPoolNewState: swapInfo.frPoolNewState,
			toPoolNewState: swapInfo.toPoolNewState,
		},
		Gas: defaultGas,
	}, nil
}

func sell(fr, to NablaPool, amountIn *int256.Int, frDecimals, toDecimals uint8) (*int256.Int, *SwapInfo, error) {
	if fr.State.Price == nil || to.State.Price == nil {
		return nil, nil, ErrStalePrice
	}

	lpFee := to.Meta.LpFee
	protocolFee := to.Meta.ProtocolFee
	backstopFee := to.Meta.BackstopFee

	curveIn := NewCurve(fr.Meta.CurveBeta, fr.Meta.CurveC)
	curveOut := NewCurve(to.Meta.CurveBeta, to.Meta.CurveC)

	// Swap-in surge fee: the input curve and the credited reserve use the reduced amount.
	if fr.Meta.SwapInFee > 0 {
		sellFee := new(int256.Int).Mul(amountIn, int256.NewInt(int64(fr.Meta.SwapInFee)))
		amountIn = sellFee.Sub(amountIn, sellFee.Quo(sellFee, feePrecision))
	}

	effectiveAmountIn := curveIn.InverseHorizontal(fr.State.Reserve, fr.State.TotalLiabilities,
		new(int256.Int).Add(fr.State.ReserveWithSlippage, amountIn), int64(frDecimals))

	temp0 := new(int256.Int).Add(fr.State.Reserve, effectiveAmountIn)
	maxCoverageRatioForSwapIn := fr.Meta.MaxCoverageRatioForSwapIn
	if maxCoverageRatioForSwapIn == nil {
		maxCoverageRatioForSwapIn = defaultMaxCoverageRatioForSwapIn
	}

	temp1 := new(int256.Int).Mul(maxCoverageRatioForSwapIn, fr.State.TotalLiabilities)
	temp1.Quo(temp1, i100)

	if temp0.Gt(temp1) {
		return nil, nil, ErrZeroSwap
	}

	rawAmountOut := new(int256.Int).Mul(effectiveAmountIn, fr.State.Price)
	if frDecimals >= toDecimals {
		rawAmountOut.Quo(rawAmountOut, to.State.Price)
		rawAmountOut.Quo(rawAmountOut, i256.TenPow(uint64(frDecimals-toDecimals)))
	} else if toDecimals > frDecimals {
		rawAmountOut.Mul(rawAmountOut, i256.TenPow(uint64(toDecimals-frDecimals)))
		rawAmountOut.Quo(rawAmountOut, to.State.Price)
	}

	bspFeeAmount := new(int256.Int).Mul(rawAmountOut, backstopFee)
	bspFeeAmount.Quo(bspFeeAmount, feePrecision)

	protocolFeeAmount := new(int256.Int).Mul(rawAmountOut, protocolFee)
	protocolFeeAmount.Quo(protocolFeeAmount, feePrecision)

	maxLpFee := new(int256.Int).Mul(rawAmountOut, lpFee)
	maxLpFee.Quo(maxLpFee, feePrecision)

	reducedReserveOut := new(int256.Int).Sub(to.State.Reserve, rawAmountOut)
	reducedReserveOut.Add(reducedReserveOut, bspFeeAmount)
	reducedReserveOut.Add(reducedReserveOut, protocolFeeAmount)

	actualLpFeeAmount := curveOut.InverseDiagonal(
		reducedReserveOut, to.State.TotalLiabilities, to.State.ReserveWithSlippage, int64(toDecimals),
	)
	if actualLpFeeAmount.Gt(maxLpFee) {
		actualLpFeeAmount = maxLpFee
	}

	actualReducedReserveOut := new(int256.Int).Add(reducedReserveOut, actualLpFeeAmount)
	actualTotalLiabilitiesOut := new(int256.Int).Add(to.State.TotalLiabilities, actualLpFeeAmount)

	reserveWithSlippageAfterAmountOut := curveOut.Psi(
		actualReducedReserveOut, actualTotalLiabilitiesOut, int64(toDecimals),
	)

	if reserveWithSlippageAfterAmountOut.Gt(to.State.ReserveWithSlippage) {
		reserveWithSlippageAfterAmountOut = to.State.ReserveWithSlippage
	}

	minReserveWithSlippageAfterAmountOut := new(int256.Int).Mul(i1e4, to.State.TotalLiabilities)
	minReserveWithSlippageAfterAmountOut.Quo(minReserveWithSlippageAfterAmountOut, i1e6)

	if reserveWithSlippageAfterAmountOut.Lte(minReserveWithSlippageAfterAmountOut) {
		return nil, nil, ErrZeroSwap
	}

	amountOut := new(int256.Int).Sub(to.State.ReserveWithSlippage, reserveWithSlippageAfterAmountOut)

	newInputReserve := new(int256.Int).Add(fr.State.Reserve, effectiveAmountIn)
	newInputReserveWithSlippage := new(int256.Int).Add(fr.State.ReserveWithSlippage, amountIn)

	newOutputReserve := new(int256.Int).Sub(actualReducedReserveOut, protocolFeeAmount)
	newOutputReserveWithSlippage := curveOut.Psi(
		newOutputReserve, actualTotalLiabilitiesOut, int64(toDecimals),
	)
	if newOutputReserveWithSlippage.Gt(reserveWithSlippageAfterAmountOut) {
		newOutputReserveWithSlippage = reserveWithSlippageAfterAmountOut
	}

	// Swap-out surge fee: cut from the final output; it stays in the out pool and leaves its state unchanged.
	if to.Meta.SwapOutFee > 0 {
		buyFee := new(int256.Int).Mul(amountOut, int256.NewInt(int64(to.Meta.SwapOutFee)))
		amountOut.Sub(amountOut, buyFee.Quo(buyFee, feePrecision))
	}

	return amountOut, &SwapInfo{
		frPoolNewState: NablaPoolState{
			Reserve:             newInputReserve,
			ReserveWithSlippage: newInputReserveWithSlippage,
			TotalLiabilities:    fr.State.TotalLiabilities,
			Price:               fr.State.Price,
		},
		toPoolNewState: NablaPoolState{
			Reserve:             newOutputReserve,
			ReserveWithSlippage: newOutputReserveWithSlippage,
			TotalLiabilities:    actualTotalLiabilitiesOut,
			Price:               to.State.Price,
		},
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	swapInfo, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		logger.Warnf("failed to update balance for nabla pool")
		return
	}

	idxIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	idxOut := s.GetTokenIndex(params.TokenAmountOut.Token)
	if idxIn < 0 || idxOut < 0 {
		return
	}

	poolIn := s.Pools[idxIn]
	poolIn.State = swapInfo.frPoolNewState
	s.Pools[idxIn] = poolIn

	poolOut := s.Pools[idxOut]
	poolOut.State = swapInfo.toPoolNewState
	s.Pools[idxOut] = poolOut
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return Meta{BlockNumber: s.Info.BlockNumber}
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Pools = slices.Clone(s.Pools)
	return &cloned
}
