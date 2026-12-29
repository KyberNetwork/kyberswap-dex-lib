package bouncetech

import (
	"slices"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim

	exchangeRate   *uint256.Int
	redemptionFee  *uint256.Int
	targetLeverage *uint256.Int
	minTxSize      *uint256.Int
	mintPaused     bool
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

var _ interface {
	pool.IPoolSim
	pool.ICalcAmtIn
} = (*PoolSimulator)(nil)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}

	exchangeRate := extra.ExchangeRate
	if exchangeRate == nil {
		exchangeRate = new(uint256.Int)
	}
	redemptionFee := extra.RedemptionFee
	if redemptionFee == nil {
		redemptionFee = new(uint256.Int)
	}
	targetLeverage := extra.TargetLeverage
	if targetLeverage == nil {
		targetLeverage = precision // default 1x (1e18)
	}
	minTxSize := extra.MinTransactionSize
	if minTxSize == nil {
		minTxSize = new(uint256.Int)
	}

	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)

	return &PoolSimulator{
		Sim:            sim,
		exchangeRate:   exchangeRate,
		redemptionFee:  redemptionFee,
		targetLeverage: targetLeverage,
		minTxSize:      minTxSize,
		mintPaused:     extra.MintPaused,
	}, nil
}

// CalcAmtOut computes the output for a mint (USDC→LT) or redeem (LT→USDC) swap.
//
// Token layout: tokens[0]=USDC, tokens[1]=LT.
//   - indexIn==0 → mint:   ltOut  = usdcIn * 1e30 / exchangeRate
//   - indexIn==1 → redeem: usdcOut = ltIn * exchangeRate / 1e30 - redemptionFee
func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut

	indexIn := s.GetTokenIndex(tokenAmountIn.Token)
	indexOut := s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}
	if tokenAmountIn.Amount.IsZero() {
		return nil, ErrZeroAmount
	}
	if s.exchangeRate.IsZero() {
		return nil, ErrZeroExchangeRate
	}

	isMint := indexIn == 0
	if isMint && s.mintPaused {
		return nil, ErrMintPaused
	}

	var amountOut, fee, grossAmountOut *uint256.Int
	var gas int64

	if isMint {
		if !s.minTxSize.IsZero() && tokenAmountIn.Amount.Lt(s.minTxSize) {
			return nil, ErrBelowMinAmount
		}
		amountOut, fee = s.calcMintOut(&tokenAmountIn.Amount)
		gas = mintGas
	} else {
		grossAmountOut, amountOut, fee = s.calcRedeemOut(&tokenAmountIn.Amount)
		gas = redeemGas

		if !s.minTxSize.IsZero() && grossAmountOut.Lt(s.minTxSize) {
			return nil, ErrBelowMinAmount
		}

		// The LT contract checks the gross base amount before paying redemption fees.
		// USDC reserve = baseAssetBalance
		if grossAmountOut.Gt(&s.Info.Reserves[0]) {
			return nil, ErrInsufficientBalance
		}
	}

	if amountOut.IsZero() {
		return nil, ErrZeroAmount
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            gas,
		SwapInfo:       SwapInfo{IsMint: isMint, Fee: *fee},
	}, nil
}

// CalcAmtIn computes the input required for a mint (USDC→LT) or redeem (LT→USDC) swap to produce at
// least tokenAmountOut. It inverts the flooring done by CalcAmtOut, so the returned amountIn is
// rounded up (ceiling).
func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	amountIn, fee, isMint, gas, err := s.calcAmtIn(params.TokenIn, params.TokenAmountOut.Token, &params.TokenAmountOut.Amount)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: params.TokenIn, Amount: *amountIn},
		Gas:           gas,
		SwapInfo:      SwapInfo{IsMint: isMint, Fee: *fee},
	}, nil
}

func (s *PoolSimulator) calcAmtIn(tokenIn, tokenOut string, amountOut *uint256.Int) (
	amountIn, fee *uint256.Int, isMint bool, gas int64, err error) {
	indexIn := s.GetTokenIndex(tokenIn)
	indexOut := s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, nil, false, 0, ErrInvalidToken
	}
	if amountOut == nil || amountOut.IsZero() {
		return nil, nil, false, 0, ErrZeroAmount
	}
	if s.exchangeRate.IsZero() {
		return nil, nil, false, 0, ErrZeroExchangeRate
	}
	isMint = indexIn == 0
	if isMint && s.mintPaused {
		return nil, nil, false, 0, ErrMintPaused
	}
	if isMint {
		amountIn = s.calcMintIn(amountOut)
		fee = new(uint256.Int)
		gas = mintGas
		if !s.minTxSize.IsZero() && amountIn.Lt(s.minTxSize) {
			return nil, nil, false, 0, ErrBelowMinAmount
		}
	} else {
		grossUsdc, err := s.calcRedeemGrossOut(amountOut)
		if err != nil {
			return nil, nil, false, 0, err
		}
		gas = redeemGas
		if !s.minTxSize.IsZero() && grossUsdc.Lt(s.minTxSize) {
			return nil, nil, false, 0, ErrBelowMinAmount
		}
		if grossUsdc.Gt(&s.Info.Reserves[0]) {
			return nil, nil, false, 0, ErrInsufficientBalance
		}
		fee = new(uint256.Int).Mul(grossUsdc, s.redemptionFee)
		fee.Div(fee, precision)
		fee.Mul(fee, s.targetLeverage)
		fee.Div(fee, precision)
		if fee.Gt(grossUsdc) {
			fee.Set(grossUsdc)
		}
		amountIn = big256.MulDivUp(new(uint256.Int), grossUsdc, mintScale, s.exchangeRate)
	}
	if amountIn.IsZero() {
		return nil, nil, false, 0, ErrZeroAmount
	}
	return amountIn, fee, isMint, gas, nil
}

// calcMintIn inverts calcMintOut: usdcIn = ceil(ltOut * exchangeRate / 1e30)
func (s *PoolSimulator) calcMintIn(ltOut *uint256.Int) *uint256.Int {
	return big256.MulDivUp(new(uint256.Int), ltOut, s.exchangeRate, mintScale)
}

// calcRedeemGrossOut inverts the net side of calcRedeemOut: given the desired net usdcOut,
// find the gross USDC amount (pre-fee) that yields at least usdcOut after the redemption fee.
//
//	netMultiplier = 1e18 - redemptionFee*targetLeverage/1e18
//	grossUsdc = ceil(usdcOut * 1e18 / netMultiplier)
func (s *PoolSimulator) calcRedeemGrossOut(usdcOut *uint256.Int) (*uint256.Int, error) {
	feeRate := big256.MulDivDown(new(uint256.Int), s.redemptionFee, s.targetLeverage, precision)
	if feeRate.Cmp(precision) >= 0 {
		return nil, ErrFeeRateTooHigh
	}
	netMultiplier := new(uint256.Int).Sub(precision, feeRate)

	return big256.MulDivUp(new(uint256.Int), usdcOut, precision, netMultiplier), nil
}

// calcMintOut: ltOut = usdcIn.scaleFrom(6).div(exchangeRate)
//
//	= usdcIn * 1e12 * 1e18 / exchangeRate
//	= usdcIn * 1e30 / exchangeRate
func (s *PoolSimulator) calcMintOut(usdcIn *uint256.Int) (*uint256.Int, *uint256.Int) {
	scaled := new(uint256.Int).Mul(usdcIn, scaleUp) // * 1e12
	scaled.Mul(scaled, precision)                   // * 1e18  → usdcIn * 1e30
	scaled.Div(scaled, s.exchangeRate)
	return scaled, new(uint256.Int) // no explicit mint fee
}

// calcRedeemOut: grossUsdc = ltIn.mul(exchangeRate).scaleTo(6)
//
//	= ltIn * exchangeRate / 1e18 / 1e12
//	fee = grossUsdc * redemptionFee * targetLeverage / 1e36
//	usdcOut = grossUsdc - fee
func (s *PoolSimulator) calcRedeemOut(ltIn *uint256.Int) (*uint256.Int, *uint256.Int, *uint256.Int) {
	// ltToBaseAmount: ltIn * exchangeRate / 1e18 / 1e12
	grossUsdc := new(uint256.Int).Mul(ltIn, s.exchangeRate)
	grossUsdc.Div(grossUsdc, precision) // / 1e18
	grossUsdc.Div(grossUsdc, scaleUp)   // / 1e12

	// redemptionFee = grossUsdc * redemptionFee * targetLeverage / 1e36
	fee := new(uint256.Int).Mul(grossUsdc, s.redemptionFee)
	fee.Div(fee, precision) // / 1e18
	fee.Mul(fee, s.targetLeverage)
	fee.Div(fee, precision) // / 1e18

	if fee.Gt(grossUsdc) {
		fee.Set(grossUsdc)
	}
	usdcOut := new(uint256.Int).Sub(grossUsdc, fee)
	return grossUsdc, usdcOut, fee
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	si, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	amountIn, amountOut := &params.TokenAmountIn.Amount, &params.TokenAmountOut.Amount

	usdcReserve, ltReserve := &s.Info.Reserves[0], &s.Info.Reserves[1]

	if si.IsMint {
		// USDC in, LT out: USDC reserve increases, LT supply increases
		usdcReserve.Add(usdcReserve, amountIn)
		ltReserve.Add(ltReserve, amountOut)
	} else {
		// LT in, USDC out: base balance decreases by gross USDC (user output + redemption fee).
		grossOut := new(uint256.Int).Add(amountOut, &si.Fee)
		if grossOut.Gt(usdcReserve) {
			usdcReserve.Clear()
		} else {
			usdcReserve.Sub(usdcReserve, grossOut)
		}
		// wraps only if more LT is redeemed than exists; no quote reads this reserve.
		ltReserve.Sub(ltReserve, amountIn)
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return map[string]any{
		"blockNumber": s.Info.BlockNumber,
	}
}

// ExchangeRate returns the current 1e18-scaled USDC-per-LT rate.
// Used by alt-fun (meta pool) to delegate USDC↔LT pricing without duplicating state.
func (s *PoolSimulator) ExchangeRate() *uint256.Int { return s.exchangeRate }
