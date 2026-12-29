package v1

import (
	"fmt"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	gas Gas

	buyTax  *uint256.Int
	sellTax *uint256.Int

	reserveA *uint256.Int
	reserveB *uint256.Int

	kLast          *uint256.Int
	bondingAddress string

	gradThreshold *uint256.Int
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	err := json.Unmarshal([]byte(entityPool.Extra), &extra)
	if err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	err = json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra)
	if err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	for _, v := range []*uint256.Int{extra.BuyTax, extra.SellTax, extra.KLast, extra.ReserveA, extra.ReserveB,
		extra.GradThreshold} {
		if v == nil {
			return nil, ErrInvalidReserve
		}
	}

	p := &PoolSimulator{
		Sim: sim,

		buyTax:         extra.BuyTax,
		sellTax:        extra.SellTax,
		kLast:          extra.KLast,
		reserveA:       extra.ReserveA,
		reserveB:       extra.ReserveB,
		gradThreshold:  extra.GradThreshold,
		bondingAddress: staticExtra.BondingAddress,

		gas: defaultGas,
	}

	return p, nil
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

	if amountIn.IsZero() {
		return nil, ErrInsufficientInputAmount
	}

	balanceA, balanceB := &s.Info.Reserves[0], &s.Info.Reserves[1]

	var (
		isBuy                    bool
		amountOut                *uint256.Int
		newBalanceA, newBalanceB *uint256.Int
		newReserveA, newReserveB *uint256.Int
	)

	// Swap from token X to VIRTUAL
	if indexIn == 0 {
		var amountOutBeforeFee *uint256.Int

		amountOutBeforeFee, amountOut = s.sell(amountIn)
		// the pair pays the sell tax too, so the amount before the tax leaves its balance
		if amountOutBeforeFee.Cmp(balanceB) > 0 {
			return nil, ErrInsufficientOutputAmount
		}

		newBalanceA = new(uint256.Int).Add(balanceA, amountIn)
		newBalanceB = new(uint256.Int).Sub(balanceB, amountOutBeforeFee) // checked above

		newReserveA = new(uint256.Int).Add(s.reserveA, amountIn)
		newReserveB = new(uint256.Int).Sub(s.reserveB, amountOutBeforeFee) // unchecked as before: the curve reserve tracks the balance

	} else {
		var amountInAfterFee *uint256.Int

		amountInAfterFee, amountOut = s.buy(amountIn)
		if amountOut.Cmp(balanceA) >= 0 {
			return nil, ErrInsufficientOutputAmount
		}

		newBalanceA = new(uint256.Int).Sub(balanceA, amountOut) // amountOut < balanceA, checked above
		newBalanceB = new(uint256.Int).Add(balanceB, amountInAfterFee)

		newReserveA = new(uint256.Int).Sub(s.reserveA, amountOut) // unchecked as before: the curve reserve tracks the balance
		newReserveB = new(uint256.Int).Add(s.reserveB, amountInAfterFee)

		isBuy = true
	}

	gas := s.gas.Swap
	if newReserveA.Cmp(s.gradThreshold) <= 0 {
		gas += bondingCurveApplicationGas
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: s.Info.Tokens[indexOut], Amount: *amountOut},
		Gas:            gas,
		SwapInfo: SwapInfo{
			IsBuy:          isBuy,
			BondingAddress: s.bondingAddress,
			TokenAddress:   s.Info.Tokens[0],
			NewReserveA:    newReserveA,
			NewReserveB:    newReserveB,
			NewBalanceA:    newBalanceA,
			NewBalanceB:    newBalanceB,
		},
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	var (
		tokenAmountOut = param.TokenAmountOut
		tokenIn        = param.TokenIn
	)

	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	amountOut := &tokenAmountOut.Amount

	if amountOut.Sign() <= 0 {
		return nil, ErrInsufficientInputAmount
	}

	balanceA, balanceB := &s.Info.Reserves[0], &s.Info.Reserves[1]

	var (
		isBuy                    bool
		amountInNeeded           *uint256.Int
		newBalanceA, newBalanceB *uint256.Int
		newReserveA, newReserveB *uint256.Int
		err                      error
	)

	// Swap from token X to VIRTUAL
	if indexOut == 1 {
		if amountOut.Cmp(balanceB) >= 0 {
			return nil, ErrInsufficientOutputAmount
		}

		var amountOutBeforeFee *uint256.Int

		amountInNeeded, amountOutBeforeFee, err = s.sellExactOut(amountOut)
		if err != nil {
			return nil, err
		}

		if amountOutBeforeFee.Cmp(balanceB) > 0 {
			return nil, ErrInsufficientOutputAmount
		}

		newBalanceA = new(uint256.Int).Add(balanceA, amountInNeeded)
		newBalanceB = new(uint256.Int).Sub(balanceB, amountOutBeforeFee) // checked above

		newReserveA = new(uint256.Int).Add(s.reserveA, amountInNeeded)
		newReserveB = new(uint256.Int).Sub(s.reserveB, amountOutBeforeFee) // unchecked as before: the curve reserve tracks the balance
	} else {
		if amountOut.Cmp(balanceA) >= 0 {
			return nil, ErrInsufficientOutputAmount
		}

		amountInNeeded, err = s.buyExactOut(amountOut)
		if err != nil {
			return nil, err
		}

		newBalanceA = new(uint256.Int).Sub(balanceA, amountOut) // amountOut < balanceA, checked above
		amountInAfterFee := s.afterBuyTax(amountInNeeded)
		newBalanceB = new(uint256.Int).Add(balanceB, amountInAfterFee)

		newReserveA = new(uint256.Int).Sub(s.reserveA, amountOut) // unchecked as before: the curve reserve tracks the balance
		newReserveB = new(uint256.Int).Add(s.reserveB, amountInAfterFee)

		isBuy = true
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: s.Info.Tokens[indexIn], Amount: *amountInNeeded},
		Gas:           s.gas.Swap,
		SwapInfo: SwapInfo{
			IsBuy:          isBuy,
			BondingAddress: s.bondingAddress,
			TokenAddress:   s.Info.Tokens[0],
			NewReserveA:    newReserveA,
			NewReserveB:    newReserveB,
			NewBalanceA:    newBalanceA,
			NewBalanceB:    newBalanceB,
		},
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	if swapInfo, ok := params.SwapInfo.(SwapInfo); ok && len(s.Info.Reserves) == 2 {
		s.reserveA = swapInfo.NewReserveA
		s.reserveB = swapInfo.NewReserveB
		s.Info.Reserves[0] = *swapInfo.NewBalanceA
		s.Info.Reserves[1] = *swapInfo.NewBalanceB
	}
}

// CloneState is unimplemented.
func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) sell(amountIn *uint256.Int) (*uint256.Int, *uint256.Int) {
	amountOut := s.getAmountsOut(amountIn, false)

	fee := s.sellTax

	txFee := new(uint256.Int).Div(
		new(uint256.Int).Mul(fee, amountOut),
		u256.U100,
	)

	amountOutAfterFee := new(uint256.Int).Sub(amountOut, txFee) // txFee is sellTax% of amountOut, sellTax <= 100

	return amountOut, amountOutAfterFee
}

// afterBuyTax returns the part of amountIn that reaches the pair.
func (s *PoolSimulator) afterBuyTax(amountIn *uint256.Int) *uint256.Int {
	txFee := new(uint256.Int).Div(
		new(uint256.Int).Mul(s.buyTax, amountIn),
		u256.U100,
	)
	return txFee.Sub(amountIn, txFee) // txFee is buyTax% of amountIn, buyTax <= 100
}

func (s *PoolSimulator) buy(amountIn *uint256.Int) (*uint256.Int, *uint256.Int) {
	amountInAfterFee := s.afterBuyTax(amountIn)

	amountOut := s.getAmountsOut(amountInAfterFee, true)

	return amountInAfterFee, amountOut
}

func (s *PoolSimulator) getAmountsOut(amountIn *uint256.Int, isBuy bool) *uint256.Int {
	var amountOut = new(uint256.Int)

	if isBuy {
		newReserveB := new(uint256.Int).Add(s.reserveB, amountIn)
		newReserveA := new(uint256.Int).Div(s.kLast, newReserveB)
		amountOut = amountOut.Sub(s.reserveA, newReserveA) // kLast <= reserveA*reserveB, else wraps as before
	} else {
		newReserveA := new(uint256.Int).Add(s.reserveA, amountIn)
		newReserveB := new(uint256.Int).Div(s.kLast, newReserveA)
		amountOut = amountOut.Sub(s.reserveB, newReserveB) // kLast <= reserveA*reserveB, else wraps as before
	}

	return amountOut
}

func (s *PoolSimulator) sellExactOut(amountOut *uint256.Int) (amountIn, amountOutBeforeFee *uint256.Int, err error) {
	defer func() {
		if r := recover(); r != nil {
			if recoveredError, ok := r.(error); ok {
				err = recoveredError
			} else {
				err = fmt.Errorf("unexpected panic: %v", r)
			}
		}
	}()

	amountOutBeforeFee = new(uint256.Int).Div(
		new(uint256.Int).Mul(amountOut, u256.U100),
		new(uint256.Int).Sub(u256.U100, s.sellTax), // sellTax <= 100 on chain
	)

	newReserveB := new(uint256.Int).Sub(s.reserveB, amountOutBeforeFee) // unchecked as before: the curve reserve tracks the balance
	newReserveA := new(uint256.Int).Div(s.kLast, newReserveB)
	amountIn = new(uint256.Int).Sub(newReserveA, s.reserveA) // kLast <= reserveA*reserveB, else wraps as before

	return
}

func (s *PoolSimulator) buyExactOut(amountOut *uint256.Int) (amountInBeforeFee *uint256.Int, err error) {
	defer func() {
		if r := recover(); r != nil {
			if recoveredError, ok := r.(error); ok {
				err = recoveredError
			} else {
				err = fmt.Errorf("unexpected panic: %v", r)
			}
		}
	}()

	newReserveA := new(uint256.Int).Sub(s.reserveA, amountOut) // unchecked as before: the curve reserve tracks the balance
	newReserveB := new(uint256.Int).Div(s.kLast, newReserveA)
	amountIn := new(uint256.Int).Sub(newReserveB, s.reserveB) // kLast <= reserveA*reserveB, else wraps as before

	amountInBeforeFee = new(uint256.Int).Div(
		new(uint256.Int).Mul(amountIn, u256.U100),
		new(uint256.Int).Sub(u256.U100, s.buyTax), // buyTax <= 100 on chain
	)

	return
}
