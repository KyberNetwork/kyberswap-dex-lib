package v2

import (
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim

	trading, launchExecuted bool

	buyTax  *uint256.Int
	sellTax *uint256.Int

	reserveA *uint256.Int
	reserveB *uint256.Int

	kLast           *uint256.Int
	bonding, router string

	gradThreshold *uint256.Int
	graduated     bool

	antiSniperBuyTaxStartValue *uint256.Int

	taxStartTime int64
	startTime    int64
	isXLaunch    bool
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	err := json.Unmarshal([]byte(ep.Extra), &extra)
	if err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	err = json.Unmarshal([]byte(ep.StaticExtra), &staticExtra)
	if err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}

	for _, v := range []*uint256.Int{extra.BuyTax, extra.SellTax, extra.KLast, extra.ReserveA, extra.ReserveB,
		extra.GradThreshold, extra.AntiSniperBuyTaxStartValue, extra.TaxStartTime, extra.StartTime} {
		if v == nil {
			return nil, ErrInvalidReserve
		}
	}

	p := &PoolSimulator{
		Sim:                        sim,
		trading:                    extra.Trading,
		launchExecuted:             extra.LaunchExecuted,
		buyTax:                     extra.BuyTax,
		sellTax:                    extra.SellTax,
		kLast:                      extra.KLast,
		reserveA:                   extra.ReserveA,
		reserveB:                   extra.ReserveB,
		gradThreshold:              extra.GradThreshold,
		bonding:                    staticExtra.Bonding,
		router:                     staticExtra.Router,
		antiSniperBuyTaxStartValue: extra.AntiSniperBuyTaxStartValue,
		taxStartTime:               int64(extra.TaxStartTime.Uint64()),
		startTime:                  int64(extra.StartTime.Uint64()),
		graduated:                  extra.Graduated,
		isXLaunch:                  extra.IsXLaunch,
	}

	return p, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.graduated {
		return nil, ErrTokenGraduated
	}

	if !s.trading || !s.launchExecuted {
		return nil, ErrInvalidTokenStatus
	}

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

	balanceA, balanceB := &s.Info.Reserves[0], &s.Info.Reserves[1]

	var (
		isBuy                    = indexIn != 0
		amountOut                *uint256.Int
		newBalanceA, newBalanceB *uint256.Int
		newReserveA, newReserveB *uint256.Int
		graduated                bool
		err                      error
	)

	if !isBuy {
		var amountOutBeforeFee *uint256.Int

		amountOutBeforeFee, amountOut, err = s.sell(amountIn)
		if err != nil {
			return nil, err
		}
		if amountOutBeforeFee.Cmp(balanceB) >= 0 {
			return nil, ErrInsufficientOutputAmount
		}

		newBalanceA = new(uint256.Int).Add(balanceA, amountIn)
		newBalanceB = new(uint256.Int).Sub(balanceB, amountOutBeforeFee) // output is below the balance checked above

		newReserveA = new(uint256.Int).Add(s.reserveA, amountIn)
		newReserveB = new(uint256.Int).Sub(s.reserveB, amountOutBeforeFee) // unchecked as before: the curve reserve tracks the balance
	} else {
		var amountInAfterFee *uint256.Int

		amountInAfterFee, amountOut, err = s.buy(amountIn)
		if err != nil {
			return nil, err
		}
		if amountOut.Cmp(balanceA) >= 0 {
			return nil, ErrInsufficientOutputAmount
		}

		newBalanceA = new(uint256.Int).Sub(balanceA, amountOut) // output is below the balance checked above
		newBalanceB = new(uint256.Int).Add(balanceB, amountInAfterFee)

		newReserveA = new(uint256.Int).Sub(s.reserveA, amountOut) // unchecked as before: the curve reserve tracks the balance
		newReserveB = new(uint256.Int).Add(s.reserveB, amountInAfterFee)
	}

	gas := lo.Ternary(isBuy, defaultBuyGas, defaultSellGas)
	if newReserveA.Cmp(s.gradThreshold) <= 0 &&
		s.calculateAntiSniperTax(time.Now().Unix()).IsZero() {
		gas += defaultOpenTradingOnUniswapGas
		graduated = true
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            gas,
		SwapInfo: SwapInfo{
			Bonding:     s.bonding,
			newReserveA: newReserveA,
			newReserveB: newReserveB,
			newBalanceA: newBalanceA,
			newBalanceB: newBalanceB,
			graduated:   graduated,
		},
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if s.graduated {
		return nil, ErrTokenGraduated
	}

	if !s.trading || !s.launchExecuted {
		return nil, ErrInvalidTokenStatus
	}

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
		isBuy                    = indexIn != 0
		amountInNeeded           *uint256.Int
		newBalanceA, newBalanceB *uint256.Int
		newReserveA, newReserveB *uint256.Int
		graduated                bool
		err                      error
	)

	if !isBuy {
		var amountOutBeforeFee *uint256.Int

		amountInNeeded, amountOutBeforeFee, err = s.sellExactOut(amountOut)
		if err != nil {
			return nil, err
		}

		if amountOutBeforeFee.Cmp(balanceB) >= 0 {
			return nil, ErrInsufficientOutputAmount
		}

		newBalanceA = new(uint256.Int).Add(balanceA, amountInNeeded)
		newBalanceB = new(uint256.Int).Sub(balanceB, amountOutBeforeFee) // output is below the balance checked above

		newReserveA = new(uint256.Int).Add(s.reserveA, amountInNeeded)
		newReserveB = new(uint256.Int).Sub(s.reserveB, amountOutBeforeFee) // unchecked as before: the curve reserve tracks the balance
	} else {
		if amountOut.Cmp(balanceA) >= 0 {
			return nil, ErrInsufficientOutputAmount
		}

		var amountInAfterFee *uint256.Int
		amountInNeeded, amountInAfterFee, err = s.buyExactOut(amountOut)
		if err != nil {
			return nil, err
		}

		newBalanceA = new(uint256.Int).Sub(balanceA, amountOut) // output is below the balance checked above
		newBalanceB = new(uint256.Int).Add(balanceB, amountInAfterFee)

		newReserveA = new(uint256.Int).Sub(s.reserveA, amountOut) // unchecked as before: the curve reserve tracks the balance
		newReserveB = new(uint256.Int).Add(s.reserveB, amountInAfterFee)
	}

	gas := lo.Ternary(isBuy, defaultBuyGas, defaultSellGas)
	if newReserveA.Cmp(s.gradThreshold) <= 0 &&
		s.calculateAntiSniperTax(time.Now().Unix()).IsZero() {
		gas += defaultOpenTradingOnUniswapGas
		graduated = true
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: *amountInNeeded},
		Gas:           gas,
		SwapInfo: SwapInfo{
			Bonding:     s.bonding,
			newReserveA: newReserveA,
			newReserveB: newReserveB,
			newBalanceA: newBalanceA,
			newBalanceB: newBalanceB,
			graduated:   graduated,
		},
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	if swapInfo, ok := params.SwapInfo.(SwapInfo); ok {
		s.reserveA = swapInfo.newReserveA
		s.reserveB = swapInfo.newReserveB
		s.Info.Reserves = []uint256.Int{*swapInfo.newBalanceA, *swapInfo.newBalanceB}
		s.graduated = swapInfo.graduated
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.router,
	}
}

func (s *PoolSimulator) calculateAntiSniperTax(now int64) *uint256.Int {
	finalStart := s.startTime
	if s.taxStartTime > 0 {
		finalStart = s.taxStartTime
	}

	if now <= finalStart {
		return new(uint256.Int).Set(s.antiSniperBuyTaxStartValue)
	}

	elapsed := now + 12 - finalStart
	taxReduction := uint256.NewInt(uint64(lo.Ternary(s.isXLaunch, elapsed, elapsed/60)))

	if s.antiSniperBuyTaxStartValue.Cmp(taxReduction) <= 0 {
		return u256.New0()
	}

	return new(uint256.Int).Sub(s.antiSniperBuyTaxStartValue, taxReduction) // start > reduction, checked above
}

func (s *PoolSimulator) cappedAntiSniperTax(now int64) *uint256.Int {
	antiSniperTax := s.calculateAntiSniperTax(now)

	sum := new(uint256.Int).Add(s.buyTax, antiSniperTax)
	if sum.Cmp(u256.U99) > 0 {
		return new(uint256.Int).Sub(u256.U99, s.buyTax) // unchecked as before: wraps only if buyTax > 99
	}

	return antiSniperTax
}

func (s *PoolSimulator) sell(amountIn *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	amountOut, err := s.getAmountsOut(amountIn, false)
	if err != nil {
		return nil, nil, err
	}

	txFee, _ := new(uint256.Int).MulDivOverflow(s.sellTax, amountOut, u256.U100)

	amountOutAfterFee := new(uint256.Int).Sub(amountOut, txFee) // txFee is sellTax% of amountOut, sellTax <= 100

	return amountOut, amountOutAfterFee, nil
}

func (s *PoolSimulator) buy(amountIn *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	now := time.Now().Unix()
	antiSniperTax := s.cappedAntiSniperTax(now)

	normalTxFee, _ := new(uint256.Int).MulDivOverflow(s.buyTax, amountIn, u256.U100)
	antiSniperTxFee, _ := new(uint256.Int).MulDivOverflow(antiSniperTax, amountIn, u256.U100)

	amountInAfterFee := new(uint256.Int).Sub(amountIn, normalTxFee) // buyTax + capped anti-sniper tax <= 99
	amountInAfterFee.Sub(amountInAfterFee, antiSniperTxFee)         // as above

	amountOut, err := s.getAmountsOut(amountInAfterFee, true)
	if err != nil {
		return nil, nil, err
	}

	return amountInAfterFee, amountOut, nil
}

func (s *PoolSimulator) getAmountsOut(amountIn *uint256.Int, isBuy bool) (*uint256.Int, error) {
	var amountOut = new(uint256.Int)

	if isBuy {
		newReserveB := new(uint256.Int).Add(s.reserveB, amountIn)
		if newReserveB.IsZero() {
			return nil, ErrDivisionByZero
		}
		newReserveA := new(uint256.Int).Div(s.kLast, newReserveB)
		amountOut = amountOut.Sub(s.reserveA, newReserveA) // kLast <= reserveA*reserveB, else wraps as before
	} else {
		newReserveA := new(uint256.Int).Add(s.reserveA, amountIn)
		if newReserveA.IsZero() {
			return nil, ErrDivisionByZero
		}
		newReserveB := new(uint256.Int).Div(s.kLast, newReserveA)
		amountOut = amountOut.Sub(s.reserveB, newReserveB) // kLast <= reserveA*reserveB, else wraps as before
	}

	return amountOut, nil
}

func (s *PoolSimulator) sellExactOut(amountOut *uint256.Int) (amountIn, amountOutBeforeFee *uint256.Int, err error) {
	taxDenom := new(uint256.Int).Sub(u256.U100, s.sellTax) // sellTax <= 100 on chain
	if taxDenom.IsZero() {
		return nil, nil, ErrDivisionByZero
	}

	amountOutBeforeFee = new(uint256.Int).Div(
		new(uint256.Int).Mul(amountOut, u256.U100),
		taxDenom,
	)

	newReserveB := new(uint256.Int).Sub(s.reserveB, amountOutBeforeFee) // unchecked as before: the curve reserve tracks the balance
	if newReserveB.IsZero() {
		return nil, nil, ErrDivisionByZero
	}

	newReserveA := new(uint256.Int).Div(s.kLast, newReserveB)
	amountIn = new(uint256.Int).Sub(newReserveA, s.reserveA) // kLast <= reserveA*reserveB, else wraps as before

	return
}

func (s *PoolSimulator) buyExactOut(amountOut *uint256.Int) (amountInBeforeFee, amountInAfterFee *uint256.Int, err error) {
	newReserveA := new(uint256.Int).Sub(s.reserveA, amountOut) // unchecked as before: amountOut < balanceA, which tracks reserveA
	if newReserveA.IsZero() {
		return nil, nil, ErrDivisionByZero
	}

	newReserveB := new(uint256.Int).Div(s.kLast, newReserveA)
	amountInAfterFee = new(uint256.Int).Sub(newReserveB, s.reserveB) // kLast <= reserveA*reserveB, else wraps as before

	now := time.Now().Unix()
	antiSniperTax := s.cappedAntiSniperTax(now)
	totalTax := new(uint256.Int).Add(s.buyTax, antiSniperTax)

	taxDenom := new(uint256.Int).Sub(u256.U100, totalTax) // totalTax <= 99 (cappedAntiSniperTax)
	if taxDenom.IsZero() {
		return nil, nil, ErrDivisionByZero
	}

	amountInBeforeFee = new(uint256.Int).Div(
		new(uint256.Int).Mul(amountInAfterFee, u256.U100),
		taxDenom,
	)

	return
}
