package hiddenocean

import (
	"math"
	"slices"
	"time"

	"github.com/KyberNetwork/int256"
	"github.com/KyberNetwork/uniswapv3-sdk-uint256/constants"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

var (
	minSqrtRatioU256 = uint256.MustFromDecimal(minSqrtRatio)
	maxSqrtRatioU256 = uint256.MustFromDecimal(maxSqrtRatio)
	q96              = constants.Q96U256
)

type PoolSimulator struct {
	pool.Sim

	sqrtPriceX96 *uint256.Int
	liquidity    *uint256.Int
	fee          uint32
	sqrtPaX96    *uint256.Int
	sqrtPbX96    *uint256.Int
	gas          int64
}

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	maxAge := lo.Ternary(params.Opts.StaleCheck, MaxAge, time.Duration(math.MaxInt64))
	if time.Since(time.Unix(params.EntityPool.Timestamp, 0)) > maxAge {
		return nil, ErrPoolStateStale
	}

	entityPool := params.EntityPool

	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:          sim,
		sqrtPriceX96: extra.SqrtPriceX96,
		liquidity:    extra.Liquidity,
		fee:          extra.Fee,
		sqrtPaX96:    extra.SqrtPaX96,
		sqrtPbX96:    extra.SqrtPbX96,
		gas:          defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenIn := params.TokenAmountIn.Token
	tokenOut := params.TokenOut
	amountIn := params.TokenAmountIn.Amount

	if amountIn.IsZero() {
		return nil, ErrZeroAmountIn
	}
	if s.liquidity == nil || s.liquidity.IsZero() {
		return nil, ErrZeroLiquidity
	}

	// Determine swap direction
	tokenInIndex := s.GetTokenIndex(tokenIn)
	tokenOutIndex := s.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, ErrInvalidToken
	}
	zeroForOne := tokenInIndex == 0

	// Determine price limit based on direction
	var sqrtPriceLimitX96 uint256.Int
	if zeroForOne {
		sqrtPriceLimitX96.Set(s.sqrtPaX96)
	} else {
		sqrtPriceLimitX96.Set(s.sqrtPbX96)
	}

	// Clamp starting price into [sqrtPaX96, sqrtPbX96]
	var sqrtPriceCurrentX96 uint256.Int
	sqrtPriceCurrentX96.Set(s.sqrtPriceX96)
	if sqrtPriceCurrentX96.Cmp(s.sqrtPaX96) < 0 {
		sqrtPriceCurrentX96.Set(s.sqrtPaX96)
	}
	if sqrtPriceCurrentX96.Cmp(s.sqrtPbX96) > 0 {
		sqrtPriceCurrentX96.Set(s.sqrtPbX96)
	}

	// Check that swap can make progress
	if zeroForOne {
		if sqrtPriceLimitX96.Cmp(&sqrtPriceCurrentX96) >= 0 {
			return nil, ErrNoSwapLimit
		}
	} else {
		if sqrtPriceLimitX96.Cmp(&sqrtPriceCurrentX96) <= 0 {
			return nil, ErrNoSwapLimit
		}
	}

	// Convert amountIn to Int256 (positive = exact input)
	amountRemainingI256 := int256.Int(amountIn)

	// Call ComputeSwapStep
	var (
		sqrtRatioNextX96 v3Utils.Uint160
		stepAmountIn     uint256.Int
		stepAmountOut    uint256.Int
		stepFeeAmount    uint256.Int
	)

	err := v3Utils.ComputeSwapStep(
		&sqrtPriceCurrentX96,
		&sqrtPriceLimitX96,
		s.liquidity,
		&amountRemainingI256,
		constants.FeeAmount(s.fee),
		&sqrtRatioNextX96,
		&stepAmountIn,
		&stepAmountOut,
		&stepFeeAmount,
	)
	if err != nil {
		return nil, err
	}

	// Calculate total consumed input (amountIn + fee)
	var totalInput uint256.Int
	totalInput.Add(&stepAmountIn, &stepFeeAmount)

	result := &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: stepAmountOut,
		},
		Gas:      s.gas,
		SwapInfo: SwapInfo{Fee: stepFeeAmount},
	}

	// Calculate remaining (unconsumed) input
	if amountIn.Gt(&totalInput) {
		remaining := &pool.TokenAmt{Token: tokenIn}
		remaining.Amount.Sub(&amountIn, &totalInput)
		result.RemainingTokenAmountIn = remaining
	}

	return result, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	tokenIn := params.TokenAmountIn.Token
	amountIn := &params.TokenAmountIn.Amount
	amountOut := &params.TokenAmountOut.Amount

	tokenInIndex := s.GetTokenIndex(tokenIn)
	zeroForOne := tokenInIndex == 0

	// Update reserves: fees are transferred to feeReceiver (not kept in pool),
	// so the pool balance only increases by (amountIn - fee).
	var amountInLessFee uint256.Int
	amountInLessFee.Set(amountIn)
	// The subtractions below wrap only for amounts CalcAmtOut did not quote (fee > amountIn, out > reserve).
	// recomputeRange then reads the same bits as the two's complement of the negative value.
	if si, ok := params.SwapInfo.(SwapInfo); ok {
		amountInLessFee.Sub(amountIn, &si.Fee)
	}
	reserveIn := &s.Info.Reserves[tokenInIndex]
	reserveIn.Add(reserveIn, &amountInLessFee)
	reserveOut := &s.Info.Reserves[1-tokenInIndex]
	reserveOut.Sub(reserveOut, amountOut)

	// Recompute sqrtPriceX96 using the consumed input (excluding fee)
	// Recompute sqrtPriceX96: use GetNextSqrtPriceFromInput
	var newSqrtPrice uint256.Int
	// Start from clamped current price
	var sqrtPriceCurrentX96 uint256.Int
	sqrtPriceCurrentX96.Set(s.sqrtPriceX96)
	if sqrtPriceCurrentX96.Cmp(s.sqrtPaX96) < 0 {
		sqrtPriceCurrentX96.Set(s.sqrtPaX96)
	}
	if sqrtPriceCurrentX96.Cmp(s.sqrtPbX96) > 0 {
		sqrtPriceCurrentX96.Set(s.sqrtPbX96)
	}

	err := v3Utils.GetNextSqrtPriceFromInput(&sqrtPriceCurrentX96, s.liquidity, &amountInLessFee, zeroForOne,
		&newSqrtPrice)
	if err != nil {
		// Fallback: keep price at limit
		if zeroForOne {
			newSqrtPrice.Set(s.sqrtPaX96)
		} else {
			newSqrtPrice.Set(s.sqrtPbX96)
		}
	}

	s.sqrtPriceX96 = new(uint256.Int).Set(&newSqrtPrice)

	// Recompute range bounds based on new reserves and oracle price (approximated by current sqrtPriceX96)
	s.recomputeRange()
}

// recomputeRange recalculates sqrtPaX96 and sqrtPbX96 from current state.
// This mirrors _computeRange from the Solidity contract.
func (s *PoolSimulator) recomputeRange() {
	if s.liquidity == nil || s.liquidity.IsZero() {
		return
	}

	sqrtP := s.sqrtPriceX96
	L := s.liquidity
	balance0 := &s.Info.Reserves[0]
	balance1 := &s.Info.Reserves[1]

	// Compute sqrtPa: sqrtPa = sqrtP - balance1 * Q96 / L
	var yOverL_Q96 uint256.Int
	// yOverL_Q96 = balance1 * Q96 / L
	var numerator uint256.Int
	numerator.Mul(balance1, q96)
	yOverL_Q96.Div(&numerator, L)

	var sqrtPaX96 uint256.Int
	if yOverL_Q96.Cmp(sqrtP) >= 0 {
		sqrtPaX96.Set(sqrtP)
	} else {
		sqrtPaX96.Sub(sqrtP, &yOverL_Q96)
		if sqrtPaX96.Cmp(minSqrtRatioU256) < 0 {
			sqrtPaX96.Set(minSqrtRatioU256)
		}
	}

	// Compute sqrtPb: sqrtPb = (L * sqrtP) / (L - balance0 * sqrtP / Q96)
	var xTimesSqrtP uint256.Int
	var tmp uint256.Int
	tmp.Mul(balance0, sqrtP)
	xTimesSqrtP.Div(&tmp, q96)

	var sqrtPbX96 uint256.Int
	if xTimesSqrtP.Cmp(L) >= 0 {
		sqrtPbX96.Set(sqrtP)
	} else {
		var num uint256.Int
		num.Mul(L, sqrtP)
		var denom uint256.Int
		denom.Sub(L, &xTimesSqrtP)
		sqrtPbX96.Div(&num, &denom)

		maxMinusOne := new(uint256.Int).Sub(maxSqrtRatioU256, uint256.NewInt(1))
		if sqrtPbX96.Cmp(maxMinusOne) > 0 {
			sqrtPbX96.Set(maxMinusOne)
		}
		sqrtPPlus1 := new(uint256.Int).Add(sqrtP, uint256.NewInt(1))
		if sqrtPbX96.Cmp(sqrtPPlus1) <= 0 {
			sqrtPbX96.Set(sqrtPPlus1)
		}
	}

	// Ensure pa < pb
	if sqrtPaX96.Cmp(&sqrtPbX96) >= 0 {
		sqrtPaX96.Set(sqrtP)
		sqrtPbX96.Set(sqrtP)
	}

	s.sqrtPaX96 = new(uint256.Int).Set(&sqrtPaX96)
	s.sqrtPbX96 = new(uint256.Int).Set(&sqrtPbX96)
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, _ string) any {
	var priceLimit uint256.Int
	// give a little more room
	if tokenIn == p.Info.Tokens[0] {
		big256.MulDivDown(&priceLimit, p.sqrtPaX96, p.sqrtPaX96, p.sqrtPriceX96)
	} else {
		big256.MulDivUp(&priceLimit, p.sqrtPbX96, p.sqrtPbX96, p.sqrtPriceX96)
	}
	return uniswapv3.PoolMeta{
		SwapFee:     p.fee,
		PriceLimit:  big256.CapPriceLimit(&priceLimit),
		BlockNumber: p.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	cloned.sqrtPriceX96 = new(uint256.Int).Set(s.sqrtPriceX96)
	cloned.liquidity = new(uint256.Int).Set(s.liquidity)
	cloned.sqrtPaX96 = new(uint256.Int).Set(s.sqrtPaX96)
	cloned.sqrtPbX96 = new(uint256.Int).Set(s.sqrtPbX96)
	return &cloned
}
