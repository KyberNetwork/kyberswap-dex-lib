package uniswapv2

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

type PoolSimulator struct {
	pool.Pool
	StaticExtra
	reserves     []*uint256.Int
	fee          *uint256.Int
	feePrecision *uint256.Int
	taxHandler   tokentax.Handler
}

// CheckUint112Overflow reports whether reserveIn + amountIn exceeds UMaxU112 (2^112-1), the
// uint112 balance cap of UniswapV2-style pairs: _update reverts with "<NAME>: OVERFLOW" when a
// swap would push a balance past it. Huge-supply tokens can park a pair's reserve near the cap,
// leaving little headroom. Note the pair receives the *effective* (pair-side) input amount.
func CheckUint112Overflow(reserveIn, amountIn *uint256.Int) bool {
	sum, overflow := new(uint256.Int).AddOverflow(reserveIn, amountIn)
	return overflow || sum.Gt(big256.UMaxU112)
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if entityPool.StaticExtra != "" {
		if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
			return nil, err
		}
	}

	reserves := make([]*uint256.Int, len(entityPool.Reserves))
	for i, reserveStr := range entityPool.Reserves {
		reserve, err := uint256.FromDecimal(reserveStr)
		if err != nil {
			return nil, ErrInvalidReserve
		}
		reserves[i] = reserve
	}

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:  entityPool.Address,
			Exchange: entityPool.Exchange,
			Type:     entityPool.Type,
			Tokens: lo.Map(entityPool.Tokens,
				func(item *entity.PoolToken, index int) string { return item.Address }),
			Reserves: lo.Map(entityPool.Reserves,
				func(item string, index int) *big.Int { return bignumber.NewBig(item) }),
			BlockNumber: entityPool.BlockNumber,
		},
		StaticExtra:  staticExtra,
		reserves:     reserves,
		fee:          uint256.NewInt(extra.Fee),
		feePrecision: uint256.NewInt(extra.FeePrecision),
		taxHandler:   tokentax.NewHandler(extra.TaxInfo),
	}, nil
}

// CalcAmountOut prices a swap with the tokens' transfer tax (tokentax.CalcAmountOut): the pair is
// paid the input less its sell tax, and pays out the output the swapper gets before its buy tax.
// The reserves move by those pair-side amounts, carried in SwapInfo.
func (s *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if !s.taxHandler.Taxes(param.TokenAmountIn.Token, param.TokenOut) {
		return s.calcAmountOut(param)
	}
	if noFOTByExchange[s.Info.Exchange] {
		return nil, ErrTaxedNoFOT
	}
	res, taxed, err := tokentax.CalcAmountOut(s.taxHandler, param, s.calcAmountOut)
	if err != nil || taxed.EffectiveAmountIn == nil {
		return res, err
	}
	res.SwapInfo = SwapInfo{EffectiveAmountIn: taxed.EffectiveAmountIn, GrossAmountOut: taxed.GrossAmountOut}
	return res, nil
}

// CalcAmountIn is the inverse of CalcAmountOut (tokentax.CalcAmountIn).
func (s *PoolSimulator) CalcAmountIn(param pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	if !s.taxHandler.Taxes(param.TokenIn, param.TokenAmountOut.Token) {
		return s.calcAmountIn(param)
	}
	if noFOTByExchange[s.Info.Exchange] {
		return nil, ErrTaxedNoFOT
	}
	res, taxed, err := tokentax.CalcAmountIn(s.taxHandler, param, s.calcAmountIn)
	if err != nil || taxed.EffectiveAmountIn == nil {
		return res, err
	}
	res.SwapInfo = SwapInfo{EffectiveAmountIn: taxed.EffectiveAmountIn, GrossAmountOut: taxed.GrossAmountOut}
	return res, nil
}

// calcAmountOut is the pair's own exact-in quote, untaxed.
func (s *PoolSimulator) calcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn, overflow := uint256.FromBig(tokenAmountIn.Amount)
	if overflow || amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}

	reserveIn := s.reserves[indexIn]
	reserveOut := s.reserves[indexOut]
	effectiveAmountIn := amountIn

	// The pair keeps balances in uint112; a swap that pushes the input-side balance past 2^112-1
	// reverts on-chain with OVERFLOW. Headroom can be near zero for huge-supply tokens.
	if CheckUint112Overflow(reserveIn, effectiveAmountIn) {
		return nil, ErrUint112Overflow
	}

	grossAmountOut := s.getAmountOut(effectiveAmountIn, reserveIn, reserveOut)
	if !grossAmountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	} else if grossAmountOut.Sign() <= 0 {
		return nil, ErrInsufficientOutputAmount
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: s.Info.Tokens[indexOut], Amount: grossAmountOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: bignumber.ZeroBI},
		Gas:            lo.CoalesceOrEmpty(s.Gas, defaultGas+extraGasByExchange[s.GetExchange()]),
	}, nil
}

// calcAmountIn is the pair's own exact-out quote, untaxed.
func (s *PoolSimulator) calcAmountIn(param pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenAmountOut, tokenIn := param.TokenAmountOut, param.TokenIn
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}
	reserveIn, reserveOut := s.reserves[indexIn], s.reserves[indexOut]

	amountOut, overflow := uint256.FromBig(tokenAmountOut.Amount)
	if overflow || amountOut.Sign() <= 0 {
		return nil, ErrInvalidAmountOut
	}
	grossAmountOut := amountOut
	if !grossAmountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	}

	effectiveAmountIn, err := s.getAmountIn(grossAmountOut, reserveIn, reserveOut)
	if err != nil {
		return nil, err
	} else if effectiveAmountIn.Sign() <= 0 {
		return nil, ErrInsufficientInputAmount
	}

	// The pair keeps balances in uint112; a swap that pushes the input-side balance past 2^112-1
	// reverts on-chain with OVERFLOW. Headroom can be near zero for huge-supply tokens.
	if CheckUint112Overflow(reserveIn, effectiveAmountIn) {
		return nil, ErrUint112Overflow
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: effectiveAmountIn.ToBig()},
		Fee:           &pool.TokenAmount{Token: s.Info.Tokens[indexIn], Amount: bignumber.ZeroBI},
		Gas:           lo.CoalesceOrEmpty(s.Gas, defaultGas+extraGasByExchange[s.GetExchange()]),
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.reserves = slices.Clone(s.reserves)
	return &cloned
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	// Reserves move by the pair-side amounts, which differ from user-side amounts when a token taxes:
	//   - sell tax: pair receives effectiveAmountIn (< amountIn); the tax stays at the token contract.
	//   - buy tax:  pair sends grossAmountOut (> user's net out); the tax stays at the token contract.
	amountIn := params.TokenAmountIn.Amount
	grossOut := params.TokenAmountOut.Amount
	if swapInfo, ok := params.SwapInfo.(SwapInfo); ok {
		if swapInfo.EffectiveAmountIn != nil {
			amountIn = swapInfo.EffectiveAmountIn
		}
		if swapInfo.GrossAmountOut != nil {
			grossOut = swapInfo.GrossAmountOut
		}
	}

	amtIn := uint256.MustFromBig(amountIn)
	s.reserves[indexIn] = amtIn.Add(s.reserves[indexIn], amtIn)
	amtOut := uint256.MustFromBig(grossOut)
	s.reserves[indexOut] = amtOut.Sub(s.reserves[indexOut], amtOut)
}

func (s *PoolSimulator) GetMetaInfo(_ string, tokenOut string) any {
	exchange := s.GetExchange()
	return PoolMeta{
		Fee:             s.fee.Uint64(),
		FeePrecision:    s.feePrecision.Uint64(),
		ApprovalAddress: lo.CoalesceOrEmpty(s.Router, routerAddressByExchange[exchange]),
		RouterSelector:  s.Selector,
		NoFOT:           noFOTByExchange[exchange],
		BlockNumber:     s.Info.BlockNumber,
		BuyTaxed:        s.taxHandler.HasBuyTax(tokenOut),
	}
}

func (s *PoolSimulator) getAmountOut(amountIn, reserveIn, reserveOut *uint256.Int) *uint256.Int {
	var numerator, denominator uint256.Int
	amountInWithFee := numerator.Mul(amountIn, numerator.Sub(s.feePrecision, s.fee))
	denominator.Add(denominator.Mul(reserveIn, s.feePrecision), amountInWithFee)
	numerator.Mul(amountInWithFee, reserveOut)
	return numerator.Div(&numerator, &denominator)
}

func (s *PoolSimulator) getAmountIn(amountOut, reserveIn, reserveOut *uint256.Int) (amountIn *uint256.Int, err error) {
	defer func() {
		if r := recover(); r != nil {
			if recoveredError, ok := r.(error); ok {
				err = recoveredError
			} else {
				err = fmt.Errorf("unexpected panic: %v", r)
			}
		}
	}()

	numerator := SafeMul(
		SafeMul(reserveIn, amountOut),
		s.feePrecision,
	)
	denominator := SafeMul(
		SafeSub(reserveOut, amountOut),
		SafeSub(s.feePrecision, s.fee),
	)

	return SafeAdd(numerator.Div(numerator, denominator), number.Number_1), nil
}
