package ondo_usdy

import (
	"fmt"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ondo-usdy/common"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim

	paused      bool
	totalShares *uint256.Int
	oraclePrice *uint256.Int

	gas Gas
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:         sim,
		paused:      extra.Paused,
		totalShares: extra.TotalShares,
		oraclePrice: extra.OraclePrice,
		gas:         defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.paused {
		return nil, ErrPoolPaused
	}

	tokenAmountIn := params.TokenAmountIn
	tokenOut := params.TokenOut

	var tokenInIndex = s.GetTokenIndex(tokenAmountIn.Token)
	var tokenOutIndex = s.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return &pool.CalcAmtOutResult{}, fmt.Errorf("invalid tokenIn or tokenOut: %v, %v", tokenAmountIn.Token, tokenOut)
	}

	var (
		amountOut *uint256.Int
		gas       int64
	)

	if s.GetAddress() == tokenOut {
		amountOut = s.wrap(&tokenAmountIn.Amount)
		gas = s.gas.Wrap
	} else {
		usdySharesAmount, err := s.unwrap(&tokenAmountIn.Amount)
		if err != nil {
			return nil, err
		}
		amountOut = usdySharesAmount
		gas = s.gas.Unwrap
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: *amountOut},
		Gas:            gas,
	}, nil
}

// CloneState returns nil: cloning is unsupported.
func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	if s.GetAddress() == params.TokenAmountOut.Token {
		shares := new(uint256.Int).Mul(&params.TokenAmountIn.Amount, common.BasisPoints)
		s.totalShares.Add(s.totalShares, shares)
	} else {
		shares := s.getSharesByRUSDY(&params.TokenAmountIn.Amount)
		s.totalShares.Sub(s.totalShares, shares)
	}
}

func (s *PoolSimulator) wrap(USDYAmount *uint256.Int) *uint256.Int {
	shares := new(uint256.Int).Mul(USDYAmount, common.BasisPoints)
	return s.getRUSDYByShares(shares)
}

func (s *PoolSimulator) getRUSDYByShares(shares *uint256.Int) *uint256.Int {
	var temp uint256.Int
	return temp.Mul(shares, s.oraclePrice).
		Div(&temp, new(uint256.Int).Mul(number.Number_1e18, common.BasisPoints))
}

func (s *PoolSimulator) unwrap(rUSDYAmount *uint256.Int) (*uint256.Int, error) {
	usdySharesAmount := s.getSharesByRUSDY(rUSDYAmount)
	if usdySharesAmount.Cmp(common.BasisPoints) < 0 {
		return nil, ErrUnwrapTooSmall
	}

	if usdySharesAmount.Cmp(s.totalShares) > 0 {
		return nil, number.ErrUnderflow
	}

	return usdySharesAmount.Div(usdySharesAmount, common.BasisPoints), nil
}

func (s *PoolSimulator) getSharesByRUSDY(rUSDYAmount *uint256.Int) *uint256.Int {
	return rUSDYAmount.
		Mul(rUSDYAmount, number.Number_1e18).
		Mul(rUSDYAmount, common.BasisPoints).
		Div(rUSDYAmount, s.oraclePrice)
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}
