package xsolvbtc

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim

	Tokens          []*entity.PoolToken
	extra           PoolExtra
	withdrawFeeRate *uint256.Int
	gas             Gas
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
		Sim:             sim,
		Tokens:          entity.ClonePoolTokens(entityPool.Tokens),
		extra:           extra,
		withdrawFeeRate: uint256.NewInt(extra.WithdrawFeeRate),
		gas:             defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.extra.Nav == nil {
		return nil, ErrNavNotSet
	}

	idIn, idOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	amountIn := &params.TokenAmountIn.Amount
	var amountOut, fee uint256.Int
	if idIn == 0 { // solvBTC aka deposit
		if !s.extra.DepositAllowed {
			return nil, ErrDepositNotAllowed
		}
		if !s.extra.Nav.IsZero() {
			if _, overflow := amountOut.MulDivOverflow(amountIn, big256.TenPow(s.Tokens[idOut].Decimals), s.extra.Nav); overflow {
				return nil, ErrOverflow
			}
		}
		if amountOut.Lt(amountIn) {
			return nil, ErrXSolvBTCAmount
		}
	} else { // xSolvBTC aka withdraw
		var factor uint256.Int
		if _, overflow := factor.MulDivOverflow(amountIn, s.extra.MaxMultiplier, BasisPoint); overflow {
			return nil, ErrOverflow
		}
		if _, overflow := amountOut.MulDivOverflow(amountIn, s.extra.Nav, big256.TenPow(s.Tokens[idIn].Decimals)); overflow {
			return nil, ErrOverflow
		}
		if _, overflow := fee.MulDivOverflow(&amountOut, s.withdrawFeeRate, BasisPoint); overflow {
			return nil, ErrOverflow
		}
		if _, underflow := amountOut.SubOverflow(&amountOut, &fee); underflow {
			return nil, ErrSolvBTCAmount
		}
		if !amountOut.Lt(&factor) {
			return nil, ErrSolvBTCAmount
		}
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: amountOut},
		Gas:            lo.Ternary(idIn == 0, s.gas.Deposit, s.gas.Withdraw),
		SwapInfo: &SwapInfo{
			IsDeposit: idIn == 0,
		},
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	return p
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
		XSolvBTC:    s.Tokens[1].Address,
	}
}
