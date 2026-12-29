package mooniswap

import (
	"slices"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	fee         *uint256.Int
	slippageFee *uint256.Int
	balAdd      [2]*uint256.Int
	balRem      [2]*uint256.Int

	StaticExtra
}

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

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:         sim,
		fee:         extra.Fee,
		slippageFee: extra.SlippageFee,
		balAdd:      [2]*uint256.Int{extra.BalAdd0, extra.BalAdd1},
		balRem:      [2]*uint256.Int{extra.BalRem0, extra.BalRem1},
		StaticExtra: staticExtra,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	indexIn := s.GetTokenIndex(param.TokenAmountIn.Token)
	indexOut := s.GetTokenIndex(param.TokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn := &param.TokenAmountIn.Amount
	if amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}

	srcBalance := s.balAdd[indexIn]
	dstBalance := s.balRem[indexOut]

	amountOut := calcAmountOut(amountIn, srcBalance, dstBalance, s.fee, s.slippageFee)
	if amountOut.IsZero() {
		return nil, ErrZeroAmount
	}

	if !amountOut.Lt(&s.Info.Reserves[indexOut]) {
		return nil, ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *amountOut},
		Gas:            defaultGas,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	indexOut := s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	amtIn, amtOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount

	s.balAdd[indexIn] = new(uint256.Int).Add(s.balAdd[indexIn], amtIn)
	// amtOut < balRem: calcAmountOut takes a fraction of it.
	s.balRem[indexOut] = new(uint256.Int).Sub(s.balRem[indexOut], amtOut)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.balAdd = [2]*uint256.Int{
		new(uint256.Int).Set(s.balAdd[0]),
		new(uint256.Int).Set(s.balAdd[1]),
	}
	cloned.balRem = [2]*uint256.Int{
		new(uint256.Int).Set(s.balRem[0]),
		new(uint256.Int).Set(s.balRem[1]),
	}
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)

	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	tokenInIndex := s.GetTokenIndex(tokenIn)
	return PoolMeta{
		IsNativeIn:  lo.Ternary(tokenInIndex == 0, s.IsNativeToken0, s.IsNativeToken1),
		IsNativeOut: lo.Ternary(tokenInIndex == 0, s.IsNativeToken1, s.IsNativeToken0),
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMeta)
	return meta.IsNativeIn
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMeta)
	return meta.IsNativeOut
}
