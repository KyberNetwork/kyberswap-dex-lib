package dexT1

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Pool
	StaticExtra

	CollateralReserves CollateralReserves
	DebtReserves       DebtReserves
	DexLimits          DexLimits
	CenterPrice        *big.Int
	ChainState         *ChainState
	view               *chainView

	Token0Decimals uint8
	Token1Decimals uint8

	SyncTimestamp            int64
	IsSwapAndArbitragePaused bool

	// deriveErr fails the simulator closed once UpdateBalance cannot derive reserves from the evolved
	// ChainState (e.g. a swap paid back all debt of an enabled-debt token, so the resolver view divides
	// by zero). Every later quote errors instead of mixing post-swap balances with pre-swap reserves.
	deriveErr error
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	// The config words are the source of truth for the module variant; recompute so snapshots
	// persisted before the oldModule flag existed (bsc) still evolve with the right semantics.
	if extra.ChainState != nil && extra.ChainState.ConfigWord0 != nil && extra.ChainState.ConfigWord1 != nil {
		extra.ChainState.OldModule = oldModuleConfig(extra.ChainState.ConfigWord0) ||
			oldModuleConfig(extra.ChainState.ConfigWord1)
	}

	fee := big.NewInt(int64(entityPool.SwapFee * FeePercentPrecision))

	sim := &PoolSimulator{
		Info: pool.PoolInfo{
			Address:  entityPool.Address,
			Exchange: entityPool.Exchange,
			Type:     entityPool.Type,
			Tokens: lo.Map(entityPool.Tokens,
				func(item *entity.PoolToken, index int) string { return item.Address }),
			Reserves: lo.Map(entityPool.Reserves,
				func(item string, index int) *big.Int { return bignumber.NewBig(item) }),
			BlockNumber: entityPool.BlockNumber,
			SwapFee:     fee,
		},
		CollateralReserves:       extra.CollateralReserves,
		DebtReserves:             extra.DebtReserves,
		DexLimits:                extra.DexLimits,
		CenterPrice:              extra.CenterPrice,
		ChainState:               extra.ChainState,
		Token0Decimals:           entityPool.Tokens[0].Decimals,
		Token1Decimals:           entityPool.Tokens[1].Decimals,
		StaticExtra:              staticExtra,
		IsSwapAndArbitragePaused: extra.IsSwapAndArbitragePaused,
		SyncTimestamp:            entityPool.Timestamp,
	}
	sim.view = buildChainView(sim.ChainState)
	return sim, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	cloned.Info.Reserves = slices.Clone(s.Info.Reserves)
	cloned.ChainState = s.ChainState.clone()
	// The decoded view is immutable; reuse it, rebound to the cloned snapshot so matches() accepts it.
	if s.view != nil && cloned.ChainState != nil {
		v := *s.view
		v.cs = cloned.ChainState
		cloned.view = &v
	}
	return &cloned
}

func (s *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if s.deriveErr != nil {
		return nil, s.deriveErr
	}
	if s.IsSwapAndArbitragePaused {
		return nil, ErrSwapAndArbitragePaused
	}

	if param.TokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrInvalidAmountIn
	}

	swap0To1 := param.TokenAmountIn.Token == s.Info.Tokens[0]

	var tokenInDecimals, tokenOutDecimals uint8
	if swap0To1 {
		tokenInDecimals = s.Token0Decimals
		tokenOutDecimals = s.Token1Decimals
	} else {
		tokenOutDecimals = s.Token0Decimals
		tokenInDecimals = s.Token1Decimals
	}

	feeFactor, revenueCut := s.feeAndRevenueCut()

	// Copy-on-write: the state is never mutated; swapInChain clones only the parts it updates.
	collateralReserves, debtReserves, dexLimits := s.CollateralReserves, s.DebtReserves, s.DexLimits
	chainState := s.ChainState
	syncTimestamp := s.SyncTimestamp
	centerPrice := s.CenterPrice

	b := &calcAmountOutBacking{}
	amountOut, err := swapInChain(swap0To1, param.TokenAmountIn.Amount, &collateralReserves, &debtReserves,
		&dexLimits, int64(tokenInDecimals), int64(tokenOutDecimals), centerPrice, syncTimestamp,
		feeFactor, revenueCut, &chainState, s.view)
	if err != nil {
		return nil, err
	}
	big256.ToBigBacked(&b.outBI, &b.outWords, &amountOut)

	if err := s.validateAmountOut(swap0To1, &b.outBI); err != nil {
		return nil, err
	}

	// fee reported on the input token: the per-leg (1-fee) reduction, summed in adjusted input units.
	// Inputs are bounded by swapInChain's checks (amountIn <= 2^128, 0 <= feeFactor <= 1e6), so the
	// product fits 256 bits and plain Mul/Div mirrors the checked Solidity math.
	var amtInU, feeFactorU, feeU uint256.Int
	amtInU.SetFromBig(param.TokenAmountIn.Amount)
	feeFactorU.SetFromBig(feeFactor)
	feeU.Sub(&fu1e6, &feeFactorU)
	feeU.Mul(&feeU, &amtInU)
	feeU.Div(&feeU, &fu1e6)
	big256.ToBigBacked(&b.feeBI, &b.feeWords, &feeU)

	b.out = pool.TokenAmount{Token: param.TokenOut, Amount: &b.outBI}
	b.fee = pool.TokenAmount{Token: param.TokenAmountIn.Token, Amount: &b.feeBI}
	b.res = pool.CalcAmountOutResult{
		TokenAmountOut: &b.out,
		Fee:            &b.fee,
		Gas:            defaultGas,
		SwapInfo: SwapInfo{
			HasNative:             s.HasNative,
			NewCollateralReserves: collateralReserves,
			NewDebtReserves:       debtReserves,
			NewDexLimits:          dexLimits,
			NewChainState:         chainState,
		},
	}
	return &b.res, nil
}

// calcAmountOutBacking holds everything a CalcAmountOut result points to, so a quote costs one
// allocation for it plus the SwapInfo interface box.
type calcAmountOutBacking struct {
	res                pool.CalcAmountOutResult
	out, fee           pool.TokenAmount
	outBI, feeBI       big.Int
	outWords, feeWords [4]big.Word
}

// feeAndRevenueCut returns the on-chain fee factor (1e6 - fee) and revenueCut (1e8 base). When the
// raw chain state is tracked these come straight from dexVariables2; otherwise the fee is derived
// from SwapFee and revenueCut defaults to no cut (1e8).
func (s *PoolSimulator) feeAndRevenueCut() (feeFactor, revenueCut *big.Int) {
	if s.ChainState != nil && s.ChainState.Fee != nil {
		return new(big.Int).Sub(SixDecimals, s.ChainState.Fee), s.ChainState.RevenueCut
	}
	fee := new(big.Int).Set(s.Info.SwapFee)
	return new(big.Int).Sub(SixDecimals, fee), EightDecimals
}

func (s *PoolSimulator) validateAmountOut(swap0To1 bool, tokenAmountOut *big.Int) error {
	if tokenAmountOut.Cmp(s.GetReserves()[lo.Ternary(swap0To1, 1, 0)]) > 0 {
		return ErrInsufficientReserve
	}

	return nil
}

func (s *PoolSimulator) CalcAmountIn(param pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	if s.deriveErr != nil {
		return nil, s.deriveErr
	}
	if s.IsSwapAndArbitragePaused {
		return nil, ErrSwapAndArbitragePaused
	}

	if param.TokenAmountOut.Amount.Sign() <= 0 {
		return nil, ErrInvalidAmountOut
	}

	swap0To1 := param.TokenAmountOut.Token == s.Info.Tokens[1]

	if err := s.validateAmountOut(swap0To1, param.TokenAmountOut.Amount); err != nil {
		return nil, err
	}

	var tokenInDecimals, tokenOutDecimals uint8
	if swap0To1 {
		tokenInDecimals = s.Token0Decimals
		tokenOutDecimals = s.Token1Decimals
	} else {
		tokenOutDecimals = s.Token0Decimals
		tokenInDecimals = s.Token1Decimals
	}

	collateralReserves := s.CollateralReserves.Clone()
	debtReserves := s.DebtReserves.Clone()
	dexLimits := s.DexLimits.Clone()
	syncTimestamp := s.SyncTimestamp
	centerPrice := s.CenterPrice

	tokenAmountIn, err := swapOut(swap0To1, param.TokenAmountOut.Amount, collateralReserves, debtReserves,
		int64(tokenInDecimals), int64(tokenOutDecimals), dexLimits, centerPrice, syncTimestamp)
	if err != nil {
		return nil, err
	}

	// fee is applied on token in
	fee := new(big.Int).Mul(tokenAmountIn, s.Info.SwapFee)
	fee = fee.Div(fee, SixDecimals)

	amountInAfterFee := new(big.Int).Add(tokenAmountIn, fee)

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: param.TokenIn, Amount: amountInAfterFee},
		Fee:           &pool.TokenAmount{Token: param.TokenIn, Amount: fee},
		Gas:           defaultGas,
		SwapInfo: SwapInfo{
			HasNative:             s.HasNative,
			NewCollateralReserves: collateralReserves,
			NewDebtReserves:       debtReserves,
			NewDexLimits:          dexLimits,
		},
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	inputAmount, outputAmount := input.Amount, output.Amount

	for i := range s.Info.Tokens {
		if s.Info.Tokens[i] == input.Token {
			s.Info.Reserves[i] = new(big.Int).Add(s.Info.Reserves[i], inputAmount)
		}
		if s.Info.Tokens[i] == output.Token {
			s.Info.Reserves[i] = new(big.Int).Sub(s.Info.Reserves[i], outputAmount)
		}
	}

	if swapInfo, ok := params.SwapInfo.(SwapInfo); ok {
		if swapInfo.NewChainState != nil {
			// Wei-exact path: reserves/limits are derived here (not per quote) from the evolved
			// ChainState. Derivation can fail on reachable post-swap state (an enabled-debt token
			// fully paid back makes the resolver view divide by zero). Fail closed: freeze at the
			// last good state and reject every later quote, never mixing post-swap balances with
			// pre-swap reserves.
			col, debt, limits, err := deriveReservesSafe(swapInfo.NewChainState,
				int64(s.Token0Decimals), int64(s.Token1Decimals))
			if err != nil {
				s.deriveErr = err
				return
			}
			s.CollateralReserves, s.DebtReserves = col, debt
			s.DexLimits = limits
			s.ChainState = swapInfo.NewChainState
			s.view = buildChainView(s.ChainState)
		} else {
			s.CollateralReserves = swapInfo.NewCollateralReserves
			s.DebtReserves = swapInfo.NewDebtReserves
			// Note: limits are updated, but are likely off for the input token until newly fetched.
			// Erring on the cautious side with too tight limits to avoid potential reverts.
			// See Comment Ref #4327563287
			s.DexLimits = swapInfo.NewDexLimits
			// An exact-out (CalcAmountIn) quote evolves reserves/limits but carries no NewChainState; drop
			// the stale ChainState so the rest of the route uses the legacy path on the updated reserves
			// instead of re-evolving from the pre-swap raw balances.
			s.ChainState = nil
			s.view = nil
		}
	}
}

// deriveReservesSafe converts an arithmetic panic in the reserve/limit derivation into an error so
// UpdateBalance can fail the simulator closed (deriveErr) instead of crashing the router or mixing
// post-swap balances with pre-swap reserves.
func deriveReservesSafe(cs *ChainState, dec0, dec1 int64) (col CollateralReserves, debt DebtReserves, limits DexLimits, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: %v", ErrReservesMathPanic, r)
		}
	}()
	col, debt, err = cs.deriveReserves(dec0, dec1)
	if err == nil {
		limits = cs.limits()
	}
	return
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolMeta{
		BlockNumber:     s.Info.BlockNumber,
		ApprovalAddress: s.GetApprovalAddress(tokenIn, tokenOut),
	}
}

func (s *PoolSimulator) GetApprovalAddress(tokenIn, _ string) string {
	return lo.Ternary(valueobject.IsNative(tokenIn), "", s.GetAddress())
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, _ string, chainId valueobject.ChainID) bool {
	return s.HasNative && valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(_, tokenOut string, chainId valueobject.ChainID) bool {
	return s.HasNative && valueobject.IsWrappedNative(tokenOut, chainId)
}

// ------------------------------------------------------------------------------------------------
// @dev the logic in the methods below mirrors the original Solidity code used in Dex, see
// https://github.com/Instadapp/fluid-contracts-public/tree/main/contracts/protocols/dex/poolT1
// ------------------------------------------------------------------------------------------------

/**
 * Given an output amount of asset and pair reserves, returns the input amount of the other asset
 * @param {number} amountOut - Desired output amount of the asset.
 * @param {number} iReserveIn - Imaginary token reserve of input amount.
 * @param {number} iReserveOut - Imaginary token reserve of output amount.
 * @returns {number} - The input amount of the other asset.
 */
func getAmountIn(amountOut *big.Int, iReserveIn *big.Int, iReserveOut *big.Int) *big.Int {
	// Both numerator and denominator are scaled to 1e6 to factor in fee scaling.
	numerator := new(big.Int).Mul(amountOut, iReserveIn)
	denominator := new(big.Int).Sub(iReserveOut, amountOut)

	// Using the swap formula: (AmountOut * iReserveX) / (iReserveY - AmountOut)
	return numerator.Div(numerator, denominator)
}

/**
 * Calculates how much of a swap should go through the collateral pool for output amount.
 * @param {number} t - Total amount out.
 * @param {number} x - Imaginary reserves of token in of collateral.
 * @param {number} y - Imaginary reserves of token out of collateral.
 * @param {number} x2 - Imaginary reserves of token in of debt.
 * @param {number} y2 - Imaginary reserves of token out of debt.
 * @returns {number} a - How much swap should go through collateral pool. Remaining will go from debt.
 * @note If a < 0 then entire trade route through debt pool and debt pool arbitrage with col pool.
 * @note If a > t then entire trade route through col pool and col pool arbitrage with debt pool.
 * @note If a > 0 & a < t then swap will route through both pools.
 */
func swapRoutingOut(t *big.Int, x *big.Int, y *big.Int, x2 *big.Int, y2 *big.Int) *big.Int {
	var xyRoot, x2y2Root big.Int
	xyRoot.Mul(x, y).Mul(&xyRoot, bI1e18).Sqrt(&xyRoot)
	x2y2Root.Mul(x2, y2).Mul(&x2y2Root, bI1e18).Sqrt(&x2y2Root)

	var tmp big.Int
	numerator := new(big.Int)
	numerator.Mul(t, &xyRoot).Add(numerator, tmp.Mul(y, &x2y2Root)).Sub(numerator, tmp.Mul(y2, &xyRoot))
	denominator := tmp.Add(&xyRoot, &x2y2Root)
	return numerator.Div(numerator, denominator)
}

/**
 * Checks if token0 reserves are sufficient compared to token1 reserves.
 * This helps prevent edge cases and ensures high precision in calculations.
 * @param {number} token0Reserves - The reserves of token0.
 * @param {number} token1Reserves - The reserves of token1.
 * @param {number} price - The current price used for calculation.
 * @returns {boolean} - Returns false if token0 reserves are too low, true otherwise.
 */
func verifyToken0Reserves(token0Reserves *big.Int, token1Reserves *big.Int, price *big.Int) bool {
	numerator := new(big.Int).Mul(token1Reserves, bI1e27)
	denominator := new(big.Int).Mul(price, MinSwapLiquidity)
	return token0Reserves.Cmp(numerator.Div(numerator, denominator)) >= 0
}

/**
 * Checks if token1 reserves are sufficient compared to token0 reserves.
 * This helps prevent edge cases and ensures high precision in calculations.
 * @param {number} token0Reserves - The reserves of token0.
 * @param {number} token1Reserves - The reserves of token1.
 * @param {number} price - The current price used for calculation.
 * @returns {boolean} - Returns false if token1 reserves are too low, true otherwise.
 */
func verifyToken1Reserves(token0Reserves *big.Int, token1Reserves *big.Int, price *big.Int) bool {
	numerator := new(big.Int).Mul(token0Reserves, price)
	denominator := new(big.Int).Mul(bI1e27, MinSwapLiquidity)
	return token1Reserves.Cmp(numerator.Div(numerator, denominator)) >= 0
}

func subLimit(l *TokenLimit, amount *big.Int) {
	l.Available = new(big.Int).Sub(l.Available, amount)
	l.ExpandsTo = new(big.Int).Sub(l.ExpandsTo, amount)
}

// applyLegacyDelta is the approximate reserve shift used when raw Liquidity balances are not tracked
// (synthetic fixtures): imaginary reserves move by the same adjusted delta as the real reserves.
func applyLegacyDelta(swap0To1 bool, deposit, payback, outCol, outDebt *big.Int, colRes *CollateralReserves, debtRes *DebtReserves) {
	if swap0To1 {
		colRes.Token0RealReserves.Add(colRes.Token0RealReserves, deposit)
		colRes.Token0ImaginaryReserves.Add(colRes.Token0ImaginaryReserves, deposit)
		colRes.Token1RealReserves.Sub(colRes.Token1RealReserves, outCol)
		colRes.Token1ImaginaryReserves.Sub(colRes.Token1ImaginaryReserves, outCol)
		if debtRes.Token0Debt != nil {
			debtRes.Token0Debt.Sub(debtRes.Token0Debt, payback)
		}
		if debtRes.Token1Debt != nil {
			debtRes.Token1Debt.Add(debtRes.Token1Debt, outDebt)
		}
		debtRes.Token0RealReserves.Add(debtRes.Token0RealReserves, payback)
		debtRes.Token0ImaginaryReserves.Add(debtRes.Token0ImaginaryReserves, payback)
		debtRes.Token1RealReserves.Sub(debtRes.Token1RealReserves, outDebt)
		debtRes.Token1ImaginaryReserves.Sub(debtRes.Token1ImaginaryReserves, outDebt)
	} else {
		colRes.Token1RealReserves.Add(colRes.Token1RealReserves, deposit)
		colRes.Token1ImaginaryReserves.Add(colRes.Token1ImaginaryReserves, deposit)
		colRes.Token0RealReserves.Sub(colRes.Token0RealReserves, outCol)
		colRes.Token0ImaginaryReserves.Sub(colRes.Token0ImaginaryReserves, outCol)
		if debtRes.Token1Debt != nil {
			debtRes.Token1Debt.Sub(debtRes.Token1Debt, payback)
		}
		if debtRes.Token0Debt != nil {
			debtRes.Token0Debt.Add(debtRes.Token0Debt, outDebt)
		}
		debtRes.Token1RealReserves.Add(debtRes.Token1RealReserves, payback)
		debtRes.Token1ImaginaryReserves.Add(debtRes.Token1ImaginaryReserves, payback)
		debtRes.Token0RealReserves.Sub(debtRes.Token0RealReserves, outDebt)
		debtRes.Token0ImaginaryReserves.Sub(debtRes.Token0ImaginaryReserves, outDebt)
	}
}

/**
 * Calculates the input amount for a given output amount in a swap operation.
 * @param {boolean} swap0to1 - Direction of the swap. True if swapping token0 for token1, false otherwise.
 * @param {number} amountOut - The amount of output token to be swapped scaled to 1e12.
 * @param {Object} colReserves - The reserves of the collateral pool scaled to 1e12.
 * @param {number} colReserves.token0RealReserves - Real reserves of token0 in the collateral pool.
 * @param {number} colReserves.token1RealReserves - Real reserves of token1 in the collateral pool.
 * @param {number} colReserves.token0ImaginaryReserves - Imaginary reserves of token0 in the collateral pool.
 * @param {number} colReserves.token1ImaginaryReserves - Imaginary reserves of token1 in the collateral pool.
 * @param {Object} debtReserves - The reserves of the debt pool scaled to 1e12.
 * @param {number} debtReserves.token0RealReserves - Real reserves of token0 in the debt pool.
 * @param {number} debtReserves.token1RealReserves - Real reserves of token1 in the debt pool.
 * @param {number} debtReserves.token0ImaginaryReserves - Imaginary reserves of token0 in the debt pool.
 * @param {number} debtReserves.token1ImaginaryReserves - Imaginary reserves of token1 in the debt pool.
 * @param {number} outDecimals - The number of decimals for the output token.
 * @param {Object} currentLimits - current borrowable & withdrawable of the pool. in token decimals.
 * @param {Object} currentLimits.borrowableToken0 - token0 borrow limit
 * @param {number} currentLimits.borrowableToken0.available - token0 instant borrowable available
 * @param {number} currentLimits.borrowableToken0.expandsTo - token0 maximum amount the available borrow amount expands to
 * @param {number} currentLimits.borrowableToken0.expandDuration - duration for token0 available to grow to expandsTo
 * @param {Object} currentLimits.borrowableToken1 - token1 borrow limit
 * @param {number} currentLimits.borrowableToken1.available - token1 instant borrowable available
 * @param {number} currentLimits.borrowableToken1.expandsTo - token1 maximum amount the available borrow amount expands to
 * @param {number} currentLimits.borrowableToken1.expandDuration - duration for token1 available to grow to expandsTo
 * @param {Object} currentLimits.withdrawableToken0 - token0 withdraw limit
 * @param {number} currentLimits.withdrawableToken0.available - token0 instant withdrawable available
 * @param {number} currentLimits.withdrawableToken0.expandsTo - token0 maximum amount the available withdraw amount expands to
 * @param {number} currentLimits.withdrawableToken0.expandDuration - duration for token0 available to grow to expandsTo
 * @param {Object} currentLimits.withdrawableToken1 - token1 withdraw limit
 * @param {number} currentLimits.withdrawableToken1.available - token1 instant withdrawable available
 * @param {number} currentLimits.withdrawableToken1.expandsTo - token1 maximum amount the available withdraw amount expands to
 * @param {number} currentLimits.withdrawableToken1.expandDuration - duration for token1 available to grow to expandsTo
 * @param {number} centerPrice - current center price used to verify reserves ratio
 * @param {number} syncTime - timestamp in seconds when the limits were synced
 * @returns {number} amountIn - The calculated input amount required for the swap.
 * @returns {error} - An error object if the operation fails.
 */
func swapOutAdjusted(
	swap0To1 bool,
	amountOut *big.Int,
	colReserves CollateralReserves,
	debtReserves DebtReserves,
	inDecimals, outDecimals int64,
	currentLimits DexLimits,
	centerPrice *big.Int,
	syncTime int64,
) (*big.Int, error) {
	var (
		colIReserveIn, colIReserveOut, debtIReserveIn, debtIReserveOut *big.Int
		colReserveIn, colReserveOut, debtReserveIn, debtReserveOut     *big.Int
		borrowable, withdrawable                                       *big.Int
	)

	if swap0To1 {
		colReserveIn = colReserves.Token0RealReserves
		colReserveOut = colReserves.Token1RealReserves
		colIReserveIn = colReserves.Token0ImaginaryReserves
		colIReserveOut = colReserves.Token1ImaginaryReserves
		debtReserveIn = debtReserves.Token0RealReserves
		debtReserveOut = debtReserves.Token1RealReserves
		debtIReserveIn = debtReserves.Token0ImaginaryReserves
		debtIReserveOut = debtReserves.Token1ImaginaryReserves
		borrowable = getExpandedLimit(syncTime, currentLimits.BorrowableToken1)
		withdrawable = getExpandedLimit(syncTime, currentLimits.WithdrawableToken1)
	} else {
		colReserveIn = colReserves.Token1RealReserves
		colReserveOut = colReserves.Token0RealReserves
		colIReserveIn = colReserves.Token1ImaginaryReserves
		colIReserveOut = colReserves.Token0ImaginaryReserves
		debtReserveIn = debtReserves.Token1RealReserves
		debtReserveOut = debtReserves.Token0RealReserves
		debtIReserveIn = debtReserves.Token1ImaginaryReserves
		debtIReserveOut = debtReserves.Token0ImaginaryReserves
		borrowable = getExpandedLimit(syncTime, currentLimits.BorrowableToken0)
		withdrawable = getExpandedLimit(syncTime, currentLimits.WithdrawableToken0)
	}

	// bring borrowable and withdrawable from token decimals to 1e12 decimals, same as amounts
	borrowable = toAdjustedAmount(borrowable, outDecimals)
	withdrawable = toAdjustedAmount(withdrawable, outDecimals)

	// Check if all reserves of collateral pool are greater than 0
	colPoolEnabled := colReserves.Token0RealReserves.Sign() > 0 &&
		colReserves.Token1RealReserves.Sign() > 0 &&
		colReserves.Token0ImaginaryReserves.Sign() > 0 &&
		colReserves.Token1ImaginaryReserves.Sign() > 0

	// Check if all reserves of debt pool are greater than 0
	debtPoolEnabled := debtReserves.Token0RealReserves.Sign() > 0 &&
		debtReserves.Token1RealReserves.Sign() > 0 &&
		debtReserves.Token0ImaginaryReserves.Sign() > 0 &&
		debtReserves.Token1ImaginaryReserves.Sign() > 0

	var a *big.Int
	if colPoolEnabled && debtPoolEnabled {
		a = swapRoutingOut(amountOut, colIReserveIn, colIReserveOut, debtIReserveIn, debtIReserveOut)
	} else if debtPoolEnabled {
		a = big.NewInt(-1) // Route from debt pool
	} else if colPoolEnabled {
		a = new(big.Int).Add(amountOut, bignumber.One) // Route from collateral pool
	} else {
		return nil, errors.New("no pools are enabled")
	}

	amountInCollateral, amountOutCollateral := new(big.Int), new(big.Int)
	amountInDebt, amountOutDebt := new(big.Int), new(big.Int)

	triggerUpdateDebtReserves := false
	triggerUpdateColReserves := false

	if a.Sign() <= 0 {
		// Entire trade routes through debt pool
		amountOutDebt = amountOut
		// getAmountIn divides by (imaginaryOut - amountOut); the chain reverts there, so bound first.
		if amountOut.Cmp(debtIReserveOut) >= 0 {
			return nil, ErrInsufficientReserve
		}
		amountInDebt = getAmountIn(amountOut, debtIReserveIn, debtIReserveOut)

		if amountOut.Cmp(debtReserveOut) > 0 {
			return nil, ErrInsufficientReserve
		}

		triggerUpdateDebtReserves = true
	} else if a.Cmp(amountOut) >= 0 {
		// Entire trade routes through collateral pool
		amountOutCollateral = amountOut
		if amountOut.Cmp(colIReserveOut) >= 0 {
			return nil, ErrInsufficientReserve
		}
		amountInCollateral = getAmountIn(amountOut, colIReserveIn, colIReserveOut)
		if amountOut.Cmp(colReserveOut) > 0 {
			return nil, ErrInsufficientReserve
		}

		triggerUpdateColReserves = true
	} else {
		// Trade routes through both pools
		amountOutCollateral = a
		amountOutDebt.Sub(amountOut, a)
		if a.Cmp(colIReserveOut) >= 0 || amountOutDebt.Cmp(debtIReserveOut) >= 0 {
			return nil, ErrInsufficientReserve
		}
		amountInCollateral = getAmountIn(a, colIReserveIn, colIReserveOut)
		amountInDebt = getAmountIn(amountOutDebt, debtIReserveIn, debtIReserveOut)

		if amountOutDebt.Cmp(debtReserveOut) > 0 || amountOutCollateral.Cmp(colReserveOut) > 0 {
			return nil, ErrInsufficientReserve
		}

		triggerUpdateDebtReserves = true
		triggerUpdateColReserves = true
	}

	// Same payback-vs-debt bound as the exact-in path (Liquidity _borrowOrPayback underflow).
	if amountInDebt.Sign() > 0 {
		tokenInDebt := debtReserves.Token1Debt
		if swap0To1 {
			tokenInDebt = debtReserves.Token0Debt
		}
		if tokenInDebt != nil && amountInDebt.Cmp(tokenInDebt) > 0 {
			return nil, ErrPaybackExceedsDebt
		}
	}

	if amountOutDebt.Cmp(borrowable) > 0 {
		return nil, ErrInsufficientBorrowable
	}

	if amountOutCollateral.Cmp(withdrawable) > 0 {
		return nil, ErrInsufficientWithdrawable
	}

	if amountInCollateral.Sign() > 0 {
		reservesRatioValid := false
		if swap0To1 {
			reservesRatioValid = verifyToken1Reserves(new(big.Int).Add(colReserveIn, amountInCollateral),
				new(big.Int).Sub(colReserveOut, amountOutCollateral), centerPrice)
		} else {
			reservesRatioValid = verifyToken0Reserves(new(big.Int).Sub(colReserveOut, amountOutCollateral),
				new(big.Int).Add(colReserveIn, amountInCollateral), centerPrice)
		}
		if !reservesRatioValid {
			return nil, ErrVerifyReservesRatiosInvalid
		}
	}
	if amountInDebt.Sign() > 0 {
		reservesRatioValid := false
		if swap0To1 {
			reservesRatioValid = verifyToken1Reserves(new(big.Int).Add(debtReserveIn, amountInDebt),
				new(big.Int).Sub(debtReserveOut, amountOutDebt), centerPrice)
		} else {
			reservesRatioValid = verifyToken0Reserves(new(big.Int).Sub(debtReserveOut, amountOutDebt),
				new(big.Int).Add(debtReserveIn, amountInDebt), centerPrice)
		}
		if !reservesRatioValid {
			return nil, ErrVerifyReservesRatiosInvalid
		}
	}

	oldPrice, newPrice := new(big.Int), new(big.Int)
	priceDiff, maxPriceDiff := new(big.Int), new(big.Int)
	// from whatever pool higher amount of swap is routing we are taking that as final price,
	// does not matter much because both pools final price should be same
	if amountOutCollateral.Cmp(amountOutDebt) > 0 {
		// new pool price from col pool
		if swap0To1 {
			oldPrice.Div(oldPrice.Mul(colIReserveOut, bI1e27), colIReserveIn)
			newPrice.Div(newPrice.Mul(newPrice.Sub(colIReserveOut, amountOutCollateral), bI1e27),
				new(big.Int).Add(colIReserveIn, amountInCollateral))
		} else {
			oldPrice.Div(oldPrice.Mul(colIReserveIn, bI1e27), colIReserveOut)
			newPrice.Div(newPrice.Mul(newPrice.Add(colIReserveIn, amountInCollateral), bI1e27),
				new(big.Int).Sub(colIReserveOut, amountOutCollateral))
		}
	} else {
		// new pool price from debt pool
		if swap0To1 {
			oldPrice.Div(oldPrice.Mul(debtIReserveOut, bI1e27), debtIReserveIn)
			newPrice.Div(newPrice.Mul(newPrice.Sub(debtIReserveOut, amountOutDebt), bI1e27),
				new(big.Int).Add(debtIReserveIn, amountInDebt))
		} else {
			oldPrice.Div(oldPrice.Mul(debtIReserveIn, bI1e27), debtIReserveOut)
			newPrice.Div(newPrice.Mul(newPrice.Add(debtIReserveIn, amountInDebt), bI1e27),
				new(big.Int).Sub(debtIReserveOut, amountOutDebt))
		}
	}
	priceDiff.Abs(priceDiff.Sub(oldPrice, newPrice))
	maxPriceDiff.Div(maxPriceDiff.Mul(oldPrice, MaxPriceDiff), TwoDecimals)
	if priceDiff.Cmp(maxPriceDiff) > 0 {
		// if price diff is > 5% then swap would revert.
		return nil, ErrInsufficientMaxPrice
	}

	if triggerUpdateColReserves {
		updateCollateralReservesAndLimits(swap0To1, amountInCollateral, amountOutCollateral, colReserves, currentLimits, outDecimals)
	}

	if triggerUpdateDebtReserves {
		updateDebtReservesAndLimits(swap0To1, amountInDebt, amountOutDebt, debtReserves, currentLimits, outDecimals)
	}

	return fromAdjustedAmount(amountInCollateral.Add(amountInCollateral, amountInDebt), inDecimals), nil
}

/**
 * Calculates the input amount for a given output amount in a swap operation.
 * @param {boolean} swap0to1 - Direction of the swap. True if swapping token0 for token1, false otherwise.
 * @param {number} amountOut - The amount of output token to be swapped.
 * @param {Object} colReserves - The reserves of the collateral pool.
 * @param {number} colReserves.token0RealReserves - Real reserves of token0 in the collateral pool.
 * @param {number} colReserves.token1RealReserves - Real reserves of token1 in the collateral pool.
 * @param {number} colReserves.token0ImaginaryReserves - Imaginary reserves of token0 in the collateral pool.
 * @param {number} colReserves.token1ImaginaryReserves - Imaginary reserves of token1 in the collateral pool.
 * @param {Object} debtReserves - The reserves of the debt pool.
 * @param {number} debtReserves.token0RealReserves - Real reserves of token0 in the debt pool.
 * @param {number} debtReserves.token1RealReserves - Real reserves of token1 in the debt pool.
 * @param {number} debtReserves.token0ImaginaryReserves - Imaginary reserves of token0 in the debt pool.
 * @param {number} debtReserves.token1ImaginaryReserves - Imaginary reserves of token1 in the debt pool.
 * @param {number} inDecimals - The number of decimals for the input token.
 * @param {number} outDecimals - The number of decimals for the output token.
 * @param {Object} currentLimits - current borrowable & withdrawable of the pool. in token decimals.
 * @param {Object} currentLimits.borrowableToken0 - token0 borrow limit
 * @param {number} currentLimits.borrowableToken0.available - token0 instant borrowable available
 * @param {number} currentLimits.borrowableToken0.expandsTo - token0 maximum amount the available borrow amount expands to
 * @param {number} currentLimits.borrowableToken0.expandDuration - duration for token0 available to grow to expandsTo
 * @param {Object} currentLimits.borrowableToken1 - token1 borrow limit
 * @param {number} currentLimits.borrowableToken1.available - token1 instant borrowable available
 * @param {number} currentLimits.borrowableToken1.expandsTo - token1 maximum amount the available borrow amount expands to
 * @param {number} currentLimits.borrowableToken1.expandDuration - duration for token1 available to grow to expandsTo
 * @param {Object} currentLimits.withdrawableToken0 - token0 withdraw limit
 * @param {number} currentLimits.withdrawableToken0.available - token0 instant withdrawable available
 * @param {number} currentLimits.withdrawableToken0.expandsTo - token0 maximum amount the available withdraw amount expands to
 * @param {number} currentLimits.withdrawableToken0.expandDuration - duration for token0 available to grow to expandsTo
 * @param {Object} currentLimits.withdrawableToken1 - token1 withdraw limit
 * @param {number} currentLimits.withdrawableToken1.available - token1 instant withdrawable available
 * @param {number} currentLimits.withdrawableToken1.expandsTo - token1 maximum amount the available withdraw amount expands to
 * @param {number} currentLimits.withdrawableToken1.expandDuration - duration for token1 available to grow to expandsTo
 * @param {number} centerPrice - current center price used to verify reserves ratio
 * @param {number} syncTime - timestamp in seconds when the limits were synced
 * @returns {number} amountIn - The calculated input amount required for the swap.
 * @returns {error} - An error object if the operation fails.
 */
func swapOut(
	swap0To1 bool,
	amountOut *big.Int,
	colReserves CollateralReserves,
	debtReserves DebtReserves,
	inDecimals int64,
	outDecimals int64,
	currentLimits DexLimits,
	centerPrice *big.Int,
	syncTime int64,
) (*big.Int, error) {
	amountIn, err := swapOutAdjusted(swap0To1, toAdjustedAmount(amountOut, outDecimals), colReserves, debtReserves,
		inDecimals, outDecimals, currentLimits, centerPrice, syncTime)
	if err != nil {
		return nil, err
	}

	return amountIn, nil
}

// Calculates the currently available swappable amount for a token limit considering expansion since last syncTime.
func getExpandedLimit(syncTime int64, limit TokenLimit) *big.Int {
	currentTime := time.Now().Unix() // get current time in seconds
	elapsedTime := currentTime - syncTime

	expandedAmount := limit.Available

	if elapsedTime < 10 {
		// if almost no time has elapsed, return available amount
		return expandedAmount
	} else if elapsedTime >= limit.ExpandDuration.Int64() {
		// if duration has passed, return max amount
		return limit.ExpandsTo
	}

	expandedAmount = new(big.Int).Sub(limit.ExpandsTo, limit.Available)
	expandedAmount.Mul(expandedAmount, big.NewInt(elapsedTime))
	expandedAmount.Div(expandedAmount, limit.ExpandDuration)
	expandedAmount.Add(expandedAmount, limit.Available)
	return expandedAmount
}

func updateCollateralReservesAndLimits(swap0To1 bool, amountIn, amountOut *big.Int, colReserves CollateralReserves,
	limits DexLimits, outDecimals int64) {
	unadjustedAmountOut := fromAdjustedAmount(amountOut, outDecimals)
	if swap0To1 {
		colReserves.Token0RealReserves.Add(colReserves.Token0RealReserves, amountIn)
		colReserves.Token0ImaginaryReserves.Add(colReserves.Token0ImaginaryReserves, amountIn)
		colReserves.Token1RealReserves.Sub(colReserves.Token1RealReserves, amountOut)
		colReserves.Token1ImaginaryReserves.Sub(colReserves.Token1ImaginaryReserves, amountOut)

		limits.WithdrawableToken1.Available.Sub(limits.WithdrawableToken1.Available, unadjustedAmountOut)
		limits.WithdrawableToken1.ExpandsTo.Sub(limits.WithdrawableToken1.ExpandsTo, unadjustedAmountOut)
	} else {
		colReserves.Token0RealReserves.Sub(colReserves.Token0RealReserves, amountOut)
		colReserves.Token0ImaginaryReserves.Sub(colReserves.Token0ImaginaryReserves, amountOut)
		colReserves.Token1RealReserves.Add(colReserves.Token1RealReserves, amountIn)
		colReserves.Token1ImaginaryReserves.Add(colReserves.Token1ImaginaryReserves, amountIn)

		limits.WithdrawableToken0.Available.Sub(limits.WithdrawableToken0.Available, unadjustedAmountOut)
		limits.WithdrawableToken0.ExpandsTo.Sub(limits.WithdrawableToken0.ExpandsTo, unadjustedAmountOut)
	}
}

func updateDebtReservesAndLimits(swap0To1 bool, amountIn, amountOut *big.Int, debtReserves DebtReserves,
	limits DexLimits, outDecimals int64) {
	unadjustedAmountOut := fromAdjustedAmount(amountOut, outDecimals)
	if swap0To1 {
		// debt-pool input pays back token0 debt, debt-pool output borrows token1 (adjusted units).
		if debtReserves.Token0Debt != nil {
			debtReserves.Token0Debt.Sub(debtReserves.Token0Debt, amountIn)
		}
		if debtReserves.Token1Debt != nil {
			debtReserves.Token1Debt.Add(debtReserves.Token1Debt, amountOut)
		}

		debtReserves.Token0RealReserves.Add(debtReserves.Token0RealReserves, amountIn)
		debtReserves.Token0ImaginaryReserves.Add(debtReserves.Token0ImaginaryReserves, amountIn)
		debtReserves.Token1RealReserves.Sub(debtReserves.Token1RealReserves, amountOut)
		debtReserves.Token1ImaginaryReserves.Sub(debtReserves.Token1ImaginaryReserves, amountOut)

		// Comment Ref #4327563287
		// if expandTo for borrowable and withdrawable match, that means they are a hard limit like liquidity layer balance
		// or utilization limit. In that case, the available swap amount should increase by `amountIn` but it's not guaranteed
		// because the actual borrow limit / withdrawal limit could be the limiting factor now, which could be even
		// only +1 bigger. So not updating in amount to avoid any revert. The same applies on all other similar cases in the code
		// below. Note a swap would anyway trigger an event, so the proper limits will be fetched shortly after the swap.
		limits.BorrowableToken1.Available.Sub(limits.BorrowableToken1.Available, unadjustedAmountOut)
		limits.BorrowableToken1.ExpandsTo.Sub(limits.BorrowableToken1.ExpandsTo, unadjustedAmountOut)
	} else {
		// debt-pool input pays back token1 debt, debt-pool output borrows token0 (adjusted units).
		if debtReserves.Token1Debt != nil {
			debtReserves.Token1Debt.Sub(debtReserves.Token1Debt, amountIn)
		}
		if debtReserves.Token0Debt != nil {
			debtReserves.Token0Debt.Add(debtReserves.Token0Debt, amountOut)
		}

		debtReserves.Token0RealReserves.Sub(debtReserves.Token0RealReserves, amountOut)
		debtReserves.Token0ImaginaryReserves.Sub(debtReserves.Token0ImaginaryReserves, amountOut)
		debtReserves.Token1RealReserves.Add(debtReserves.Token1RealReserves, amountIn)
		debtReserves.Token1ImaginaryReserves.Add(debtReserves.Token1ImaginaryReserves, amountIn)

		limits.BorrowableToken0.Available.Sub(limits.BorrowableToken0.Available, unadjustedAmountOut)
		limits.BorrowableToken0.ExpandsTo.Sub(limits.BorrowableToken0.ExpandsTo, unadjustedAmountOut)
	}
}

func toAdjustedAmount(amount *big.Int, decimals int64) *big.Int {
	diff := decimals - DexAmountsDecimals
	result := new(big.Int)

	switch {
	case diff == 0:
		return result.Set(amount)
	case diff > 0:
		return result.Div(amount, bignumber.TenPowInt(diff))
	default:
		return result.Mul(amount, bignumber.TenPowInt(-diff))
	}
}

func fromAdjustedAmount(adjustedAmount *big.Int, decimals int64) *big.Int {
	diff := decimals - DexAmountsDecimals
	result := new(big.Int)

	switch {
	case diff == 0:
		return result.Set(adjustedAmount)
	case diff < 0:
		return result.Div(adjustedAmount, bignumber.TenPowInt(-diff))
	default:
		return result.Mul(adjustedAmount, bignumber.TenPowInt(diff))
	}
}
