package rsethl2

import (
	"strings"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(p entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(p)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(p.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:   sim,
		Extra: extra,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	var (
		tokenAmountIn = params.TokenAmountIn
		tokenOut      = params.TokenOut
	)

	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 || indexIn >= len(s.Info.Tokens)-1 || indexOut != len(s.Info.Tokens)-1 {
		return nil, ErrInvalidToken
	}

	amountIn := &params.TokenAmountIn.Amount
	var feeAmount, amountAfterFee, rsETHAmount uint256.Int
	if _, overflow := feeAmount.MulDivOverflow(amountIn, s.Fee, big256.UBasisPoint); overflow {
		return nil, number.ErrOverflow
	}
	if _, underflow := amountAfterFee.SubOverflow(amountIn, &feeAmount); underflow {
		return nil, number.ErrUnderflow
	}

	rate := big256.BONE // WETH
	if indexIn != len(s.Info.Tokens)-2 {
		rate = s.SupportedTokenRates[indexIn] // supported tokens
	}
	if s.RSETHRate.IsZero() {
		return nil, number.ErrDivByZero
	}
	if _, overflow := rsETHAmount.MulDivOverflow(&amountAfterFee, rate, s.RSETHRate); overflow {
		return nil, number.ErrOverflow
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: rsETHAmount,
		},
		Gas: defaultGas,
	}, nil
}

func (s *PoolSimulator) UpdateState(pool.UpdateStateParams) {}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolExtra{
		TokenInIsNative:  strings.EqualFold(tokenIn, s.Info.Tokens[len(s.Info.Tokens)-2]),
		TokenOutIsNative: strings.EqualFold(tokenOut, s.Info.Tokens[len(s.Info.Tokens)-2]),
		BlockNumber:      s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	index := s.GetTokenIndex(address)
	if index < 0 || index == len(s.Info.Tokens)-1 || len(s.Info.Tokens) < 2 ||
		(!s.NativeEnabled && index == len(s.Info.Tokens)-2) {
		return nil
	}
	return []string{s.Info.Tokens[len(s.Info.Tokens)-1]}
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	index := s.GetTokenIndex(address)
	if index < 0 || index != len(s.Info.Tokens)-1 {
		return nil
	}

	return s.Info.Tokens[:len(s.Info.Tokens)-lo.Ternary(s.NativeEnabled, 1, 2)]
}
