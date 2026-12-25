package brownfi

import (
	"slices"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

type (
	PoolSimulator struct {
		pool.Sim
		fee          *uint256.Int
		feePrecision *uint256.Int
		kappa        *uint256.Int
		oPrice       *uint256.Int
	}
)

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

	return &PoolSimulator{
		Sim:          sim,
		fee:          uint256.NewInt(extra.Fee),
		feePrecision: uint256.NewInt(extra.FeePrecision),
		kappa:        bignumber.NewUint256(extra.Kappa),
		oPrice:       bignumber.NewUint256(extra.OPrice),
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	var (
		tokenAmountIn = param.TokenAmountIn
		tokenOut      = param.TokenOut
	)
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn := &tokenAmountIn.Amount

	if amountIn.Sign() <= 0 {
		return nil, ErrInsufficientInputAmount
	}

	reserveIn, reserveOut := &s.Info.Reserves[indexIn], &s.Info.Reserves[indexOut]

	if reserveIn.Sign() <= 0 || reserveOut.Sign() <= 0 {
		return nil, ErrInsufficientLiquidity
	}

	// the pair's _update reverts above uint112
	if uniswapv2.CheckUint112Overflow(reserveIn, amountIn) {
		return nil, uniswapv2.ErrUint112Overflow
	}

	zeroForOne := lo.Ternary(indexIn == 0, true, false)
	amountOut, overflow := getAmountOut(amountIn, reserveOut, s.kappa, s.oPrice, s.fee, s.feePrecision, zeroForOne)
	if overflow {
		return nil, ErrInvalidAmountIn
	}
	if !amountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *amountOut},
		Gas:            defaultGas,
	}, nil
}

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

	s.Info.Reserves[indexIn].Add(&s.Info.Reserves[indexIn], &params.TokenAmountIn.Amount)
	// amountOut < reserveOut: the quote refuses any output that is not.
	s.Info.Reserves[indexOut].Sub(&s.Info.Reserves[indexOut], &params.TokenAmountOut.Amount)
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		Fee:          s.fee.Uint64(),
		FeePrecision: s.feePrecision.Uint64(),
		BlockNumber:  s.Info.BlockNumber,
	}
}
