package spendle

import (
	"slices"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	UnstakeNumerator uint256.Int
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

	s := &PoolSimulator{
		Sim: sim,
	}
	if _, underflow := s.UnstakeNumerator.SubOverflow(POne, uint256.NewInt(extra.InstantUnstakeFeeRate)); underflow {
		return nil, ErrInvalidAmount
	}
	return s, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	indexOut, amtOut := p.GetTokenIndex(param.TokenOut), param.TokenAmountIn.Amount
	if indexOut == 0 {
		big256.MulDivDown(&amtOut, &amtOut, &p.UnstakeNumerator, POne)
	}
	if amtOut.Gt(&p.Info.Reserves[indexOut]) {
		return nil, ErrInvalidAmount
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: amtOut},
		Gas:            gasUnstake,
	}, nil
}

func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	indexOut := p.GetTokenIndex(param.TokenAmountOut.Token)
	amount := param.TokenAmountOut.Amount
	if amount.Gt(&p.Info.Reserves[indexOut]) {
		return nil, ErrInvalidAmount
	}
	if indexOut == 0 {
		if p.UnstakeNumerator.IsZero() {
			return nil, ErrInvalidAmount
		}
		big256.MulDivUp(&amount, &amount, POne, &p.UnstakeNumerator)
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: param.TokenIn, Amount: amount},
		Gas:           gasUnstake,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	return &cloned
}

func (p *PoolSimulator) UpdateState(param pool.UpdateStateParams) {
	tokenAmtIn, tokenAmtOut := param.TokenAmountIn, param.TokenAmountOut
	inIndex, outIndex := p.GetTokenIndex(tokenAmtIn.Token), p.GetTokenIndex(tokenAmtOut.Token)
	in, out := &p.Info.Reserves[inIndex], &p.Info.Reserves[outIndex]
	in.Add(in, &tokenAmtIn.Amount)
	out.Sub(out, &tokenAmtOut.Amount) // CalcAmtOut/In cap the output at the reserve
}

func (p *PoolSimulator) GetMetaInfo(_, _ string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}
