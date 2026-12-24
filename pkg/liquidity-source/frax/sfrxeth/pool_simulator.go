package sfrxeth

import (
	"github.com/samber/lo"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim

	submitPaused bool
	totalSupply  *uint256.Int
	totalAssets  *uint256.Int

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
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:          sim,
		submitPaused: extra.SubmitPaused,
		totalAssets:  uint256.MustFromDecimal(entityPool.Reserves[0]),
		totalSupply:  uint256.MustFromDecimal(entityPool.Reserves[1]),
		gas:          defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.submitPaused {
		return nil, ErrSubmitPaused
	}

	if params.TokenAmountIn.Token != s.Info.Tokens[0] || params.TokenOut != s.Info.Tokens[1] {
		return nil, ErrInvalidToken
	}

	amountOut, err := s.submitAndDeposit(&params.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: *amountOut},
		Gas:            s.gas.SubmitAndDeposit,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	s.totalSupply.Add(s.totalSupply, &params.TokenAmountOut.Amount)
	s.totalAssets.Add(s.totalAssets, &params.TokenAmountIn.Amount)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == s.Info.Tokens[1] {
		return []string{s.Info.Tokens[0]}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == s.Info.Tokens[0] {
		return []string{s.Info.Tokens[1]}
	}
	return []string{}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}

func (s *PoolSimulator) submitAndDeposit(amountIn *uint256.Int) (*uint256.Int, error) {
	return s.previewDeposit(amountIn)
}

func (s *PoolSimulator) previewDeposit(assets *uint256.Int) (*uint256.Int, error) {
	if s.totalSupply.IsZero() {
		return assets.Clone(), nil
	}

	shares, overflow := new(uint256.Int).MulDivOverflow(assets, s.totalSupply, s.totalAssets)
	if overflow {
		return nil, number.ErrOverflow
	}
	return shares, nil
}
