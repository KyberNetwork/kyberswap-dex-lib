package aavev3

import (
	"slices"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	extra           Extra
	aavePoolAddress string
}

var maxReserve = big256.UMax.Dec()

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	// NoCapReserve exceeds uint256, and no amount can reach the max value either
	entityPool.Reserves = lo.Map(entityPool.Reserves, func(r string, _ int) string {
		return lo.Ternary(r == NoCapReserve, maxReserve, r)
	})
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:             sim,
		extra:           extra,
		aavePoolAddress: staticExtra.AavePoolAddress,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	indexIn, indexOut := s.GetTokenIndex(param.TokenAmountIn.Token), s.GetTokenIndex(param.TokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	isSupply := indexIn == 1

	// Validate swap output is smaller than available liquidity (reserve[1])
	// For withdraw (indexIn == 0, indexOut == 1), output is token[1] which is the asset token
	if !isSupply {
		if param.TokenAmountIn.Amount.Gt(&s.Info.Reserves[1]) {
			return nil, ErrSwapOutputExceedsLiquidity
		}
	} else if param.TokenAmountIn.Amount.Gt(&s.Info.Reserves[0]) {
		// Validate swap input does not exceed supply cap (reserve[0])
		// For supply (indexIn == 1, indexOut == 0), input is token[1] which is the asset token
		return nil, ErrSwapInputExceedsSupplyCap
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: param.TokenAmountIn.Amount},
		Gas:            lo.Ternary(isSupply, supplyGas, withdrawGas),
		SwapInfo: &SwapInfo{
			IsSupply:        isSupply,
			AavePoolAddress: s.aavePoolAddress,
		},
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	indexIn, indexOut := s.GetTokenIndex(param.TokenIn), s.GetTokenIndex(param.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	isSupply := indexIn == 1

	// Validate swap output is smaller than available liquidity (reserve[1])
	// For withdraw (indexIn == 0, indexOut == 1), output is token[1] which is the asset token
	if !isSupply {
		if param.TokenAmountOut.Amount.Gt(&s.Info.Reserves[1]) {
			return nil, ErrSwapOutputExceedsLiquidity
		}
	} else if param.TokenAmountOut.Amount.Gt(&s.Info.Reserves[0]) {
		// Validate swap output does not exceed supply cap (reserve[0])
		// For supply (indexIn == 1, indexOut == 0), output is token[0] which is the aToken
		return nil, ErrSwapInputExceedsSupplyCap
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: param.TokenIn, Amount: param.TokenAmountOut.Amount},
		Gas:           lo.Ternary(isSupply, supplyGas, withdrawGas),
		SwapInfo: &SwapInfo{
			IsSupply:        isSupply,
			AavePoolAddress: s.aavePoolAddress,
		},
	}, nil
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	amount := &params.TokenAmountOut.Amount
	// supply cap (reserve[0]) gains what a withdraw takes from liquidity (reserve[1]), and the reverse on supply
	up, down := 0, 1
	if s.GetTokenIndex(params.TokenAmountIn.Token) != 0 {
		up, down = 1, 0
	}
	reserves := slices.Clone(s.Info.Reserves)
	if _, overflow := reserves[up].AddOverflow(&reserves[up], amount); overflow {
		reserves[up].SetAllOne()
	}
	reserves[down].Sub(&reserves[down], amount) // the quote rejects amounts above the reserve
	s.Info.Reserves = reserves
}
