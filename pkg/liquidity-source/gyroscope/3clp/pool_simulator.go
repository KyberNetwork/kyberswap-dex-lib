package gyro3clp

import (
	"errors"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/gyroscope/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var (
	ErrPoolPaused         = errors.New("pool is paused")
	ErrInvalidToken       = errors.New("invalid token")
	ErrInvalidReserve     = errors.New("invalid reserve")
	ErrInvalidAmountIn    = errors.New("invalid amount in")
	ErrNotFoundThirdToken = errors.New("not found third token")
)

type PoolSimulator struct {
	pool.Sim

	paused            bool
	scalingFactors    []*uint256.Int
	swapFeePercentage *uint256.Int
	root3Alpha        *uint256.Int
	poolTokenInfos    []PoolTokenInfo

	vault  string
	poolID string

	poolType    string
	poolTypeVer int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var (
		extra       Extra
		staticExtra StaticExtra
	)

	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:               sim,
		paused:            extra.Paused,
		scalingFactors:    staticExtra.ScalingFactors,
		swapFeePercentage: extra.SwapFeePercentage,
		root3Alpha:        staticExtra.Root3Alpha,
		poolTokenInfos:    extra.PoolTokenInfos,
		vault:             staticExtra.Vault,
		poolID:            staticExtra.PoolID,
		poolType:          staticExtra.PoolType,
		poolTypeVer:       staticExtra.PoolTypeVer,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.paused {
		return nil, ErrPoolPaused
	}

	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if indexIn == -1 || indexOut == -1 {
		return nil, ErrInvalidToken
	}

	scalingFactorTokenIn, scalingFactorTokenOut := s.scalingFactors[indexIn], s.scalingFactors[indexOut]

	balanceTokenIn, err := s._upscale(&s.Info.Reserves[indexIn], scalingFactorTokenIn)
	if err != nil {
		return nil, ErrInvalidReserve
	}

	balanceTokenOut, err := s._upscale(&s.Info.Reserves[indexOut], scalingFactorTokenOut)
	if err != nil {
		return nil, ErrInvalidReserve
	}

	amountIn := &params.TokenAmountIn.Amount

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

	virtualOffset, err := s._calculateVirtualOffset(
		indexIn, indexOut, balanceTokenIn, balanceTokenOut,
	)
	if err != nil {
		return nil, err
	}

	amountOut, err := Gyro3CLPMath._calcOutGivenIn(
		balanceTokenIn, balanceTokenOut, amountInAfterFee, virtualOffset,
	)
	if err != nil {
		return nil, err
	}

	amountOut, err = s._downscaleDown(amountOut, scalingFactorTokenOut)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: *amountOut},
		Gas:            defaultGas.Swap,
	}, nil
}

func (s *PoolSimulator) _calculateVirtualOffset(indexIn, indexOut int, balanceTokenIn, balanceTokenOut *uint256.Int) (*uint256.Int, error) {
	balances := make([]*uint256.Int, 3)
	balances[0] = balanceTokenIn
	balances[1] = balanceTokenOut

	indexToken3, scalingFactor3, err := s._getThirdToken(indexIn, indexOut)
	if err != nil {
		return nil, err
	}

	balances[2], err = s._getScaledTokenBalance(indexToken3, scalingFactor3)
	if err != nil {
		return nil, err
	}

	return s._calculateVirtualOffset_2(balances)
}

func (s *PoolSimulator) _calculateVirtualOffset_2(balances []*uint256.Int) (*uint256.Int, error) {
	invariant, err := Gyro3CLPMath._calculateInvariant(balances, s.root3Alpha)
	if err != nil {
		return nil, err
	}

	return math.GyroFixedPoint.MulDown(invariant, s.root3Alpha)
}

func (s *PoolSimulator) _getScaledTokenBalance(idx int, scalingFactor *uint256.Int) (*uint256.Int, error) {
	balance := new(uint256.Int).Add(
		s.poolTokenInfos[idx].Cash,
		s.poolTokenInfos[idx].Managed,
	)

	balance, err := math.GyroFixedPoint.MulDown(balance, scalingFactor)
	if err != nil {
		return nil, err
	}

	return balance, nil
}

func (s *PoolSimulator) _getThirdToken(indexIn, indexOut int) (int, *uint256.Int, error) {
	for idx, token := range s.Info.Tokens {
		if token != s.Info.Tokens[indexIn] && token != s.Info.Tokens[indexOut] {
			return idx, s.scalingFactors[idx], nil
		}
	}
	return -1, nil, ErrNotFoundThirdToken
}

func (s *PoolSimulator) _upscale(amount, scalingFactor *uint256.Int) (*uint256.Int, error) {
	return math.GyroFixedPoint.MulDown(amount, scalingFactor)
}

func (s *PoolSimulator) _downscaleDown(amount, scalingFactor *uint256.Int) (*uint256.Int, error) {
	return math.GyroFixedPoint.DivDown(amount, scalingFactor)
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

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	for idx, token := range s.Info.Tokens {
		if token == params.TokenAmountIn.Token {
			s.Info.Reserves[idx].Add(&s.Info.Reserves[idx], &params.TokenAmountIn.Amount)
		}

		if token == params.TokenAmountOut.Token {
			// amountOut is below the reserve: the pool math rejects anything larger
			s.Info.Reserves[idx].Sub(&s.Info.Reserves[idx], &params.TokenAmountOut.Amount)
		}
	}
}

// CloneState returns nil: cloning is not supported.
func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }
