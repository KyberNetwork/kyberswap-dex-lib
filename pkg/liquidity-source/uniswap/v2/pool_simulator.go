package uniswapv2

import (
	"fmt"
	"slices"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

type PoolSimulator struct {
	pool.Sim
	StaticExtra
	// reserves are what quotes read and UpdateState moves. Info.Reserves keeps the pool's published ones.
	reserves     []uint256.Int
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

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil || slices.Contains(entityPool.Reserves, "") {
		return nil, ErrInvalidReserve
	}

	return &PoolSimulator{
		Sim:          sim,
		StaticExtra:  staticExtra,
		reserves:     slices.Clone(sim.Info.Reserves),
		fee:          uint256.NewInt(extra.Fee),
		feePrecision: uint256.NewInt(extra.FeePrecision),
		taxHandler:   tokentax.NewHandler(extra.TaxInfo),
	}, nil
}

// CalcAmtOut prices a swap with the tokens' transfer tax (tokentax.CalcAmountOut): the pair is
// paid the input less its sell tax, and pays out the output the swapper gets before its buy tax.
// The reserves move by those pair-side amounts, carried in SwapInfo.
func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	res, taxed, err := tokentax.CalcAmtOut(s.taxHandler, param, s.calcAmtOut)
	if err != nil || taxed.EffectiveAmountIn == nil {
		return res, err
	}
	res.SwapInfo = taxed
	return res, nil
}

// CalcAmtIn is the inverse of CalcAmtOut (tokentax.CalcAmtIn).
func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	res, taxed, err := tokentax.CalcAmtIn(s.taxHandler, param, s.calcAmtIn)
	if err != nil || taxed.EffectiveAmountIn == nil {
		return res, err
	}
	res.SwapInfo = taxed
	return res, nil
}

// calcAmtOut is the pair's own exact-in quote, untaxed.
func (s *PoolSimulator) calcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut
	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountIn := tokenAmountIn.Amount
	if amountIn.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}

	reserveIn := &s.reserves[indexIn]
	reserveOut := &s.reserves[indexOut]

	effectiveAmountIn := &amountIn
	if CheckUint112Overflow(reserveIn, effectiveAmountIn) {
		return nil, ErrUint112Overflow
	}

	grossAmountOut := s.getAmountOut(effectiveAmountIn, reserveIn, reserveOut)
	if !grossAmountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	} else if grossAmountOut.Sign() <= 0 {
		return nil, ErrInsufficientOutputAmount
	}

	result := &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *grossAmountOut},
		Gas:            lo.CoalesceOrEmpty(s.Gas, defaultGas+extraGasByExchange[s.GetExchange()]),
	}
	return result, nil
}

// calcAmtIn is the pair's own exact-out quote, untaxed.
func (s *PoolSimulator) calcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenAmountOut, tokenIn := param.TokenAmountOut, param.TokenIn
	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}
	reserveIn, reserveOut := &s.reserves[indexIn], &s.reserves[indexOut]

	amountOut := &tokenAmountOut.Amount
	if amountOut.IsZero() {
		return nil, ErrInvalidAmountOut
	}
	if !amountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	}

	amountIn, err := s.getAmountIn(amountOut, reserveIn, reserveOut)
	if err != nil {
		return nil, err
	} else if amountIn.Sign() <= 0 {
		return nil, ErrInsufficientInputAmount
	}

	// The pair keeps balances in uint112; a swap that pushes the input-side balance past 2^112-1
	// reverts on-chain with OVERFLOW. Headroom can be near zero for huge-supply tokens.
	if CheckUint112Overflow(reserveIn, amountIn) {
		return nil, ErrUint112Overflow
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: s.Info.Tokens[indexIn], Amount: *amountIn},
		Gas:           lo.CoalesceOrEmpty(s.Gas, defaultGas+extraGasByExchange[s.GetExchange()]),
	}, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.reserves = slices.Clone(s.reserves)
	return &cloned
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	indexIn, indexOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return
	}

	// Reserves move by the pair-side amounts, which differ from user-side amounts when a token taxes:
	//   - sell tax: pair receives effectiveAmountIn (< amountIn); the tax stays at the token contract.
	//   - buy tax:  pair sends grossAmountOut (> user's net out); the tax stays at the token contract.
	amountIn, grossOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount
	if swapInfo, ok := params.SwapInfo.(SwapInfo); ok {
		if swapInfo.EffectiveAmountIn != nil {
			amountIn = swapInfo.EffectiveAmountIn
		}
		if swapInfo.GrossAmountOut != nil {
			grossOut = swapInfo.GrossAmountOut
		}
	}

	s.reserves[indexIn].Add(&s.reserves[indexIn], amountIn)
	// grossOut < reserveOut: the quote refuses any output that is not.
	s.reserves[indexOut].Sub(&s.reserves[indexOut], grossOut)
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
