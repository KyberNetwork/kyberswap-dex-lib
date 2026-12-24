package ethervista

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	chainID valueobject.ChainID
	gas     Gas
	extra   Extra
}

var _ = pool.RegisterFactory1(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool, chainID valueobject.ChainID) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:     sim,
		chainID: chainID,
		gas:     defaultGas,
		extra:   extra,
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

	amountIn := &tokenAmountIn.Amount // a copy: param is by value

	// Take Router fee if swap from ETH -> Token
	if valueobject.IsWrappedNative(param.TokenAmountIn.Token, s.chainID) {
		amountIn.Sub(amountIn, s.extra.USDCToETHBuyTotalFee) // a wrap sets bit 255, refused below
	}

	if amountIn.Sign() < 0 {
		return nil, ErrInsufficientInputAmount
	}

	reserveIn, reserveOut := &s.Info.Reserves[indexIn], &s.Info.Reserves[indexOut]

	if reserveIn.Sign() <= 0 || reserveOut.Sign() <= 0 {
		return nil, ErrInsufficientLiquidity
	}

	amountOut := s.getAmountOut(amountIn, reserveIn, reserveOut)
	if valueobject.IsWrappedNative(param.TokenOut, s.chainID) {
		amountOut.Sub(amountOut, s.extra.USDCToETHSellTotalFee) // a wrap sets bit 255, refused below
	}

	if amountOut.Sign() <= 0 {
		return nil, ErrInsufficientOutputAmount
	} else if !amountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *amountOut},
		Gas:            s.gas.Swap,
	}, nil
}

// CloneState returns nil: the pool has never been cloneable.
func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	s.Info.Reserves[indexIn].Add(&s.Info.Reserves[indexIn], &params.TokenAmountIn.Amount)
	// amountOut < reserveOut: the quote refuses any output that is not.
	s.Info.Reserves[indexOut].Sub(&s.Info.Reserves[indexOut], &params.TokenAmountOut.Amount)
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolMeta{
		RouterAddress:   s.extra.RouterAddress,
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.GetApprovalAddress(tokenIn, tokenOut),
	}
}

func (s *PoolSimulator) GetApprovalAddress(tokenIn, _ string) string {
	if valueobject.IsNative(tokenIn) {
		return ""
	}

	return s.extra.RouterAddress
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return valueobject.IsWrappedNative(tokenOut, chainId)
}

func (s *PoolSimulator) getAmountOut(amountIn, reserveIn, reserveOut *uint256.Int) *uint256.Int {
	numerator := new(uint256.Int).Mul(amountIn, reserveOut)
	denominator := new(uint256.Int).Add(reserveIn, amountIn)

	return new(uint256.Int).Div(numerator, denominator)
}
