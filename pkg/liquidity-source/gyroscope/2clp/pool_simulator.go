package gyro2clp

import (
	"errors"
	"math/big"
	"slices"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/gyroscope/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

var (
	ErrPoolPaused      = errors.New("pool is paused")
	ErrInvalidToken    = errors.New("invalid token")
	ErrInvalidReserve  = errors.New("invalid reserve")
	ErrInvalidAmountIn = errors.New("invalid amount in")
)

type PoolSimulator struct {
	pool.Pool

	// paused: `getPausedState`
	paused bool

	// scalingFactors: 10^(18-decimals)
	scalingFactors []*uint256.Int

	// swapFeePercentage: `getMicsData`
	swapFeePercentage *uint256.Int

	// sqrtParameters: `getSqrtParameters`
	sqrtParameters []*uint256.Int

	vault  string
	poolID string

	poolType    string
	poolTypeVer int

	values *valuesEntry `msgpack:"-"` // values of the state the pool was made with (values_cache.go); a decoded simulator finds them per quote
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var (
		extra       Extra
		staticExtra StaticExtra

		tokens   = make([]string, len(entityPool.Tokens))
		reserves = make([]*big.Int, len(entityPool.Tokens))
	)

	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	for idx := 0; idx < len(entityPool.Tokens); idx++ {
		tokens[idx] = entityPool.Tokens[idx].Address
		reserves[idx] = bignumber.NewBig10(entityPool.Reserves[idx])
	}

	poolInfo := pool.PoolInfo{
		Address:     entityPool.Address,
		Exchange:    entityPool.Exchange,
		Type:        entityPool.Type,
		Tokens:      tokens,
		Reserves:    reserves,
		BlockNumber: entityPool.BlockNumber,
	}

	sim := &PoolSimulator{
		Info:              poolInfo,
		paused:            extra.Paused,
		scalingFactors:    staticExtra.ScalingFactors,
		swapFeePercentage: extra.SwapFeePercentage,
		sqrtParameters:    staticExtra.SqrtParameters,
		vault:             staticExtra.Vault,
		poolID:            staticExtra.PoolID,
		poolType:          staticExtra.PoolType,
		poolTypeVer:       staticExtra.PoolTypeVer,
	}
	sim.cacheValues()
	return sim, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if s.paused {
		return nil, ErrPoolPaused
	}

	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if indexIn == -1 || indexOut == -1 {
		return nil, ErrInvalidToken
	}

	scalingFactorTokenIn, scalingFactorTokenOut := s.scalingFactors[indexIn], s.scalingFactors[indexOut]

	balanceTokenIn, overflow := uint256.FromBig(s.Info.Reserves[indexIn])
	if overflow {
		return nil, ErrInvalidReserve
	}

	balanceTokenOut, overflow := uint256.FromBig(s.Info.Reserves[indexOut])
	if overflow {
		return nil, ErrInvalidReserve
	}

	balanceTokenIn, err := s._upscale(balanceTokenIn, scalingFactorTokenIn)
	if err != nil {
		return nil, ErrInvalidReserve
	}

	balanceTokenOut, err = s._upscale(balanceTokenOut, scalingFactorTokenOut)
	if err != nil {
		return nil, ErrInvalidReserve
	}

	amountIn, overflow := uint256.FromBig(params.TokenAmountIn.Amount)
	if overflow {
		return nil, ErrInvalidAmountIn
	}

	_, virtualParamIn, virtualParamOut, err := s._calculateCurrentValues(balanceTokenIn, balanceTokenOut, indexIn == 0)
	if err != nil {
		return nil, err
	}

	feeAmount, err := math.GyroFixedPoint.MulUp(amountIn, s.swapFeePercentage)
	if err != nil {
		return nil, err
	}

	amountInAfterFee, err := math.GyroFixedPoint.Sub(amountIn, feeAmount)
	if err != nil {
		return nil, err
	}

	amountInAfterFee, err = s._upscale(amountInAfterFee, scalingFactorTokenIn)
	if err != nil {
		return nil, err
	}

	amountOut, err := Gyro2CLPMath._calcOutGivenIn(balanceTokenIn, balanceTokenOut, amountInAfterFee, virtualParamIn, virtualParamOut)
	if err != nil {
		return nil, err
	}

	amountOut, err = s._downscaleDown(amountOut, scalingFactorTokenOut)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: amountOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: feeAmount.ToBig()},
		Gas:            defaultGas.Swap,
	}, nil
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolMetaInfo{
		Vault:           s.vault,
		PoolID:          s.poolID,
		TokenOutIndex:   s.GetTokenIndex(tokenOut),
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.GetApprovalAddress(tokenIn, tokenOut),
	}
}

func (s *PoolSimulator) GetApprovalAddress(_, _ string) string {
	return s.vault
}

// CloneState is a copy of s that UpdateBalance can change without changing s: UpdateBalance only puts new
// reserves into Info.Reserves, so the copy gets a slice of its own, and the rest is never changed after it is made.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	for idx, token := range s.Info.Tokens {
		if token == params.TokenAmountIn.Token {
			s.Info.Reserves[idx] = new(big.Int).Add(
				s.Info.Reserves[idx],
				params.TokenAmountIn.Amount,
			)
		}

		if token == params.TokenAmountOut.Token {
			s.Info.Reserves[idx] = new(big.Int).Sub(
				s.Info.Reserves[idx],
				params.TokenAmountOut.Amount,
			)
		}
	}
	s.values = nil // a changed state is solved per quote, as before
}

func (s *PoolSimulator) _upscale(amount, scalingFactor *uint256.Int) (*uint256.Int, error) {
	return math.GyroFixedPoint.MulDown(amount, scalingFactor)
}

func (s *PoolSimulator) _downscaleDown(amount, scalingFactor *uint256.Int) (*uint256.Int, error) {
	return math.GyroFixedPoint.DivDown(amount, scalingFactor)
}

func (s *PoolSimulator) _calculateCurrentValues(
	balanceTokenIn,
	balanceTokenOut *uint256.Int,
	tokenInIsToken0 bool,
) (
	*uint256.Int,
	*uint256.Int,
	*uint256.Int,
	error,
) {
	var balances []*uint256.Int
	if tokenInIsToken0 {
		balances = []*uint256.Int{balanceTokenIn, balanceTokenOut}
	} else {
		balances = []*uint256.Int{balanceTokenOut, balanceTokenIn}
	}

	currentInvariant, virtualParam, err, ok := s.cachedValues(balances)
	if !ok {
		currentInvariant, virtualParam, err = s.currentValues(balances)
	}
	if err != nil {
		return nil, nil, nil, err
	}

	var virtualParamIn, virtualParamOut *uint256.Int
	if tokenInIsToken0 {
		virtualParamIn, virtualParamOut = virtualParam[0], virtualParam[1]
	} else {
		virtualParamIn, virtualParamOut = virtualParam[1], virtualParam[0]
	}

	return currentInvariant, virtualParamIn, virtualParamOut, nil
}

// _getVirtualParameters
// https://github.com/gyrostable/concentrated-lps/blob/7e9bd3b20dd52663afca04ca743808b1d6a9521f/contracts/2clp/Gyro2CLPPool.sol#L108C14-L108C35
func (s *PoolSimulator) _getVirtualParameters(sqrtParams []*uint256.Int, invariant *uint256.Int) ([]*uint256.Int, error) {
	virtualParameters0, err := s._virtualParameters(true, sqrtParams[1], invariant)
	if err != nil {
		return nil, err
	}

	virtualParameters1, err := s._virtualParameters(false, sqrtParams[0], invariant)
	if err != nil {
		return nil, err
	}

	return []*uint256.Int{virtualParameters0, virtualParameters1}, nil
}

// _virtualParameters
// https://github.com/gyrostable/concentrated-lps/blob/7e9bd3b20dd52663afca04ca743808b1d6a9521f/contracts/2clp/Gyro2CLPPool.sol#L119
func (s *PoolSimulator) _virtualParameters(parameter0 bool, sqrtParam, invariant *uint256.Int) (*uint256.Int, error) {
	if parameter0 {
		return Gyro2CLPMath._calculateVirtualParameter0(invariant, sqrtParam)
	}

	return Gyro2CLPMath._calculateVirtualParameter1(invariant, sqrtParam)
}
