package uniswapv1

import (
	"slices"

	"github.com/holiman/uint256"
	"github.com/pkg/errors"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	// reserves are what quotes read and UpdateState moves. Info.Reserves keeps the pool's published ones.
	reserves []uint256.Int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil || slices.Contains(entityPool.Reserves, "") {
		return nil, errors.Errorf("invalid reserve %v", entityPool.Reserves)
	}

	return &PoolSimulator{Sim: sim, reserves: slices.Clone(sim.Info.Reserves)}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn := &tokenAmountIn.Amount
	if amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}

	reserveIn := &s.reserves[indexIn]
	reserveOut := &s.reserves[indexOut]

	amountOut, err := s.getInputPrice(amountIn, reserveIn, reserveOut)
	if err != nil {
		return nil, err
	} else if !amountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	} else if amountOut.IsZero() {
		return nil, ErrInsufficientOutputAmount
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *amountOut},
		Gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenAmountOut, tokenIn := param.TokenAmountOut, param.TokenIn
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}
	reserveIn, reserveOut := &s.reserves[indexIn], &s.reserves[indexOut]

	amountOut := &tokenAmountOut.Amount
	if amountOut.IsZero() {
		return nil, ErrInvalidAmountOut
	} else if !amountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	}

	amountIn, err := s.getOutputPrice(amountOut, reserveIn, reserveOut)
	if err != nil {
		return nil, err
	} else if amountIn.IsZero() {
		return nil, ErrInsufficientInputAmount
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: s.Info.Tokens[indexIn], Amount: *amountIn},
		Gas:           defaultGas,
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.reserves = slices.Clone(s.reserves)
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	s.reserves[indexIn].Add(&s.reserves[indexIn], &params.TokenAmountIn.Amount)
	// amountOut < reserveOut: both quotes refuse any output that is not.
	s.reserves[indexOut].Sub(&s.reserves[indexOut], &params.TokenAmountOut.Amount)
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolMeta{
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.GetApprovalAddress(tokenIn, tokenOut),
	}
}

func (s *PoolSimulator) GetApprovalAddress(tokenIn, _ string) string {
	return lo.Ternary(valueobject.IsNative(tokenIn), "", s.GetAddress())
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}

// def getInputPrice(input_amount: uint256, input_reserve: uint256, output_reserve: uint256) -> uint256:
//
//	assert input_reserve > 0 and output_reserve > 0
//	input_amount_with_fee: uint256 = input_amount * 997
//	numerator: uint256 = input_amount_with_fee * output_reserve
//	denominator: uint256 = (input_reserve * 1000) + input_amount_with_fee
//	return numerator / denominator
func (s *PoolSimulator) getInputPrice(inputAmount, inputReserve, outputReserve *uint256.Int) (*uint256.Int, error) {
	var inputAmountWithFee, numerator, denominator uint256.Int

	// the Vyper math reverts on overflow
	_, of1 := inputAmountWithFee.MulOverflow(inputAmount, U997)
	_, of2 := numerator.MulOverflow(&inputAmountWithFee, outputReserve)
	denominator.Mul(inputReserve, U1000)
	_, of3 := denominator.AddOverflow(&denominator, &inputAmountWithFee)
	if of1 || of2 || of3 {
		return nil, ErrInvalidAmountIn
	}

	return numerator.Div(&numerator, &denominator), nil
}

// def getOutputPrice(output_amount: uint256, input_reserve: uint256, output_reserve: uint256) -> uint256:
//
//	assert input_reserve > 0 and output_reserve > 0
//	numerator: uint256 = input_reserve * output_amount * 1000
//	denominator: uint256 = (output_reserve - output_amount) * 997
//	return numerator / denominator + 1
func (s *PoolSimulator) getOutputPrice(outputAmount, inputReserve, outputReserve *uint256.Int) (*uint256.Int, error) {
	var numerator, denominator uint256.Int

	// the Vyper math reverts on overflow
	_, of1 := numerator.MulOverflow(inputReserve, outputAmount)
	_, of2 := numerator.MulOverflow(&numerator, U1000)
	if of1 || of2 {
		return nil, ErrInvalidAmountOut
	}

	denominator.Sub(outputReserve, outputAmount)
	denominator.Mul(&denominator, U997)

	result := numerator.Div(&numerator, &denominator)
	return result.AddUint64(result, 1), nil
}
