package ringswap

import (
	"fmt"
	"slices"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	fee          *uint256.Int
	feePrecision *uint256.Int

	originalReserves uniswapv2.ReserveData
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)
var _ = pool.RegisterUseSwapLimit(DexType)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	var originalReserves uniswapv2.ReserveData
	if err := json.Unmarshal([]byte(entityPool.Extra), &originalReserves); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:              sim,
		fee:              uint256.NewInt(staticExtra.Fee),
		feePrecision:     uint256.NewInt(staticExtra.FeePrecision),
		originalReserves: originalReserves,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	var getLimit func(string) *uint256.Int
	if param.Limit != nil {
		getLimit = param.Limit.GetLimit
	}
	return s.calcAmtOut(param, getLimit)
}

// calcAmtOut is the shared uint256 core. getLimit is nil when the caller passed no swap limit.
func (s *PoolSimulator) calcAmtOut(param pool.CalcAmtOutParams, getLimit func(string) *uint256.Int) (*pool.CalcAmtOutResult, error) {
	var (
		tokenAmountIn = param.TokenAmountIn
		tokenOut      = param.TokenOut
	)

	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, uniswapv2.ErrInvalidToken
	}

	if indexIn%2 == indexOut%2 {
		return nil, ErrTokenSwapNotAllowed
	}

	isWrapIn := indexIn < 2
	isUnwrapOut := indexOut < 2

	amountIn := &tokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, uniswapv2.ErrInsufficientInputAmount
	}

	reserveIn, reserveOut, err := s.getReserves(indexIn, indexOut)
	if err != nil {
		return nil, err
	}

	// the pair's _update reverts above uint112, and the math below would wrap for a huge input
	if uniswapv2.CheckUint112Overflow(reserveIn, amountIn) {
		return nil, uniswapv2.ErrUint112Overflow
	}

	amountOut := s.getAmountOut(amountIn, reserveIn, reserveOut)
	if amountOut.Cmp(reserveOut) >= 0 {
		return nil, uniswapv2.ErrInsufficientLiquidity
	}

	wTokenIn, wTokenOut, err := s.getWrappedTokens(indexIn, indexOut)
	if err != nil {
		return nil, err
	}

	// Ensure that amountOut does not exceed original reserve
	if isUnwrapOut {
		if getLimit == nil {
			return nil, ErrNoSwapLimit
		}
		limit := getLimit(wTokenOut)
		if limit == nil || amountOut.Cmp(limit) >= 0 {
			return nil, uniswapv2.ErrInsufficientLiquidity
		}
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *amountOut},
		// NOTE: we don't use fee to update balance so that we don't need to calculate it. I put it number.Zero to avoid null pointer exception
		Gas: defaultGas,
		SwapInfo: SwapInfo{
			WTokenIn:    wTokenIn,
			WTokenOut:   wTokenOut,
			IsToken0To1: indexIn%2 == 0,
			IsWrapIn:    isWrapIn,
			IsUnwrapOut: isUnwrapOut,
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

	if indexIn%2 == indexOut%2 {
		return nil, ErrTokenSwapNotAllowed
	}

	isWrapIn := indexIn < 2
	isUnwrapOut := indexOut < 2

	amountOut := &tokenAmountOut.Amount
	if amountOut.IsZero() {
		return nil, uniswapv2.ErrInsufficientOutputAmount
	}

	reserveIn, reserveOut, err := s.getReserves(indexIn, indexOut)
	if err != nil {
		return nil, err
	}

	if amountOut.Cmp(reserveOut) >= 0 {
		return nil, uniswapv2.ErrInsufficientLiquidity
	}

	wTokenIn, wTokenOut, err := s.getWrappedTokens(indexIn, indexOut)
	if err != nil {
		return nil, err
	}

	// Ensure that amountOut does not exceed original reserve
	if isUnwrapOut {
		if param.Limit == nil {
			return nil, ErrNoSwapLimit
		}
		if limit := param.Limit.GetLimit(wTokenOut); limit == nil || !amountOut.Lt(limit) {
			return nil, uniswapv2.ErrInsufficientLiquidity
		}
	}

	amountIn, err := s.getAmountIn(amountOut, reserveIn, reserveOut)
	if err != nil {
		return nil, err
	}

	if amountIn.Cmp(reserveIn) > 0 {
		return nil, uniswapv2.ErrInsufficientLiquidity
	}

	balanceIn := new(uint256.Int).Add(reserveIn, amountIn)
	balanceOut := new(uint256.Int).Sub(reserveOut, amountOut)

	balanceInAdjusted := new(uint256.Int).Sub(
		new(uint256.Int).Mul(balanceIn, s.feePrecision),
		new(uint256.Int).Mul(amountIn, s.fee),
	)
	balanceOutAdjusted := new(uint256.Int).Mul(balanceOut, s.feePrecision)

	kBefore := new(uint256.Int).Mul(new(uint256.Int).Mul(reserveIn, reserveOut),
		new(uint256.Int).Mul(s.feePrecision, s.feePrecision))
	kAfter := new(uint256.Int).Mul(balanceInAdjusted, balanceOutAdjusted)

	if kAfter.Cmp(kBefore) < 0 {
		return nil, uniswapv2.ErrInvalidK
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: s.Info.Tokens[indexIn], Amount: *amountIn},
		Gas:           defaultGas,
		SwapInfo: SwapInfo{
			WTokenIn:    wTokenIn,
			WTokenOut:   wTokenOut,
			IsToken0To1: indexIn%2 == 0,
			IsWrapIn:    isWrapIn,
			IsUnwrapOut: isUnwrapOut,
		},
	}, nil
}

// CloneState copies the reserves slice, which is all UpdateState writes.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	reserveIn, reserveOut := &s.Info.Reserves[indexIn%2], &s.Info.Reserves[indexOut%2]
	reserveIn.Add(reserveIn, &params.TokenAmountIn.Amount)
	// amountOut < reserveOut: both quotes refuse any output that is not.
	reserveOut.Sub(reserveOut, &params.TokenAmountOut.Amount)

	swapInfo, ok := params.SwapInfo.(SwapInfo)
	if !ok || params.SwapLimit == nil {
		return
	}

	deltaIn := lo.Ternary(swapInfo.IsWrapIn, &params.TokenAmountIn.Amount, big256.U0)
	deltaOut := lo.Ternary(swapInfo.IsUnwrapOut, &params.TokenAmountOut.Amount, big256.U0)

	_, _, _ = params.SwapLimit.UpdateLimit(swapInfo.WTokenOut, swapInfo.WTokenIn, deltaOut, deltaIn)
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return uniswapv2.PoolMeta{
		Fee:             s.fee.Uint64(),
		FeePrecision:    s.feePrecision.Uint64(),
		ApprovalAddress: s.GetApprovalAddress(tokenIn, tokenOut),
		BlockNumber:     s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) GetApprovalAddress(tokenIn, _ string) string {
	// If wrap in
	if idx := s.GetTokenIndex(tokenIn); idx >= 0 && idx < 2 {
		return s.Info.Tokens[idx+2]
	}

	return ""
}

func (s *PoolSimulator) getReserves(indexIn, indexOut int) (*uint256.Int, *uint256.Int, error) {
	reserveInIndex, reserveOutIndex := indexIn%2, indexOut%2

	if reserveInIndex >= len(s.Info.Reserves) || reserveOutIndex >= len(s.Info.Reserves) {
		return nil, nil, ErrReserveIndexOutOfBounds
	}

	reserveIn, reserveOut := &s.Info.Reserves[reserveInIndex], &s.Info.Reserves[reserveOutIndex]

	if reserveIn.IsZero() || reserveOut.IsZero() {
		return nil, nil, uniswapv2.ErrInsufficientLiquidity
	}

	return reserveIn, reserveOut, nil
}

func (s *PoolSimulator) getWrappedTokens(indexIn, indexOut int) (wTokenIn, wTokenOut string, err error) {
	wTokenInIndex := indexIn%2 + 2
	wTokenOutIndex := indexOut%2 + 2

	if wTokenInIndex >= len(s.Info.Tokens) || wTokenOutIndex >= len(s.Info.Tokens) {
		return "", "", ErrTokenIndexOutOfBounds
	}

	return s.Info.Tokens[wTokenInIndex], s.Info.Tokens[wTokenOutIndex], nil
}

func (s *PoolSimulator) getAmountOut(amountIn, reserveIn, reserveOut *uint256.Int) *uint256.Int {
	amountInWithFee := new(uint256.Int).Mul(amountIn, new(uint256.Int).Sub(s.feePrecision, s.fee))
	numerator := new(uint256.Int).Mul(amountInWithFee, reserveOut)
	denominator := new(uint256.Int).Add(new(uint256.Int).Mul(reserveIn, s.feePrecision), amountInWithFee)

	return new(uint256.Int).Div(numerator, denominator)
}

func (s *PoolSimulator) getAmountIn(amountOut, reserveIn, reserveOut *uint256.Int) (amountIn *uint256.Int, err error) {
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
		uniswapv2.SafeSub(s.feePrecision, s.fee),
	)

	return uniswapv2.SafeAdd(new(uint256.Int).Div(numerator, denominator), number.Number_1), nil
}

func (s *PoolSimulator) CalcLimit() map[string]*uint256.Int {
	tokens := s.GetTokens()

	limits := make(map[string]*uint256.Int, len(tokens))

	if len(tokens) == 4 {
		limits[tokens[2]] = clone(s.originalReserves.Reserve0)
		limits[tokens[3]] = clone(s.originalReserves.Reserve1)
	}

	return limits
}

func clone(x *uint256.Int) *uint256.Int {
	if x == nil {
		return nil
	}
	return x.Clone()
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	result := make([]string, 0, len(s.Info.Tokens))
	var tokenIndex = s.GetTokenIndex(address)
	if tokenIndex < 0 {
		return result
	}

	for i := 0; i < len(s.Info.Tokens); i += 1 {
		// ringswap: indexIn%2 == indexOut%2 is not allowed
		if i != tokenIndex && i%2 != tokenIndex%2 {
			result = append(result, s.Info.Tokens[i])
		}
	}

	return result
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	return s.CanSwapTo(address)
}
