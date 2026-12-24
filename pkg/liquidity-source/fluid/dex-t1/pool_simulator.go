package dexT1

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Sim
	StaticExtra

	SwapFee uint256.Int // 1e6 base

	CollateralReserves CollateralReserves
	DebtReserves       DebtReserves
	DexLimits          DexLimits
	CenterPrice        *uint256.Int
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

	base, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	sim := &PoolSimulator{
		Sim:                      base,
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
	sim.SwapFee.SetUint64(uint64(int64(entityPool.SwapFee * FeePercentPrecision)))
	sim.view = buildChainView(sim.ChainState)
	return sim, nil
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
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

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.deriveErr != nil {
		return nil, s.deriveErr
	}
	if s.IsSwapAndArbitragePaused {
		return nil, ErrSwapAndArbitragePaused
	}

	if param.TokenAmountIn.Amount.IsZero() {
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
	var err error
	b.out.Amount, err = swapInChain(swap0To1, &param.TokenAmountIn.Amount, &collateralReserves, &debtReserves,
		&dexLimits, int64(tokenInDecimals), int64(tokenOutDecimals), centerPrice, syncTimestamp,
		&feeFactor, revenueCut, &chainState, s.view)
	if err != nil {
		return nil, err
	}

	if err := s.validateAmountOut(swap0To1, &b.out.Amount); err != nil {
		return nil, err
	}

	b.out.Token = param.TokenOut
	b.res = pool.CalcAmtOutResult{
		TokenAmountOut: &b.out,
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

// calcAmountOutBacking holds everything a CalcAmtOut result points to, so a quote costs one
// allocation for it plus the SwapInfo interface box.
type calcAmountOutBacking struct {
	res pool.CalcAmtOutResult
	out pool.TokenAmt
}

// feeAndRevenueCut returns the on-chain fee factor (1e6 - fee) and revenueCut (1e8 base). When the
// raw chain state is tracked these come straight from dexVariables2; otherwise the fee is derived
// from SwapFee and revenueCut defaults to no cut (1e8).
func (s *PoolSimulator) feeAndRevenueCut() (feeFactor uint256.Int, revenueCut *uint256.Int) {
	if s.ChainState != nil && s.ChainState.Fee != nil {
		feeFactor.Sub(SixDecimals, s.ChainState.Fee)
		return feeFactor, s.ChainState.RevenueCut
	}
	feeFactor.Sub(SixDecimals, &s.SwapFee)
	return feeFactor, EightDecimals
}

func (s *PoolSimulator) validateAmountOut(swap0To1 bool, tokenAmountOut *uint256.Int) error {
	reserve := &s.Info.Reserves[lo.Ternary(swap0To1, 1, 0)]
	// a reserve below zero (two's complement) covers nothing
	if reserve.Sign() < 0 || tokenAmountOut.Gt(reserve) {
		return ErrInsufficientReserve
	}

	return nil
}

func (s *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	if s.deriveErr != nil {
		return nil, s.deriveErr
	}
	if s.IsSwapAndArbitragePaused {
		return nil, ErrSwapAndArbitragePaused
	}

	if param.TokenAmountOut.Amount.IsZero() {
		return nil, ErrInvalidAmountOut
	}

	swap0To1 := param.TokenAmountOut.Token == s.Info.Tokens[1]

	if err := s.validateAmountOut(swap0To1, &param.TokenAmountOut.Amount); err != nil {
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

	tokenAmountIn, err := swapOut(swap0To1, &param.TokenAmountOut.Amount, collateralReserves, debtReserves,
		int64(tokenInDecimals), int64(tokenOutDecimals), dexLimits, centerPrice, syncTimestamp)
	if err != nil {
		return nil, err
	}

	// fee is applied on token in
	var fee uint256.Int
	big256.MulDivDown(&fee, tokenAmountIn, &s.SwapFee, SixDecimals)

	res := &pool.TokenAmt{Token: param.TokenIn}
	res.Amount.Add(tokenAmountIn, &fee)

	return &pool.CalcAmtInResult{
		TokenAmountIn: res,
		Gas:           defaultGas,
		SwapInfo: SwapInfo{
			HasNative:             s.HasNative,
			NewCollateralReserves: collateralReserves,
			NewDebtReserves:       debtReserves,
			NewDexLimits:          dexLimits,
		},
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut

	for i := range s.Info.Tokens {
		if s.Info.Tokens[i] == input.Token {
			s.Info.Reserves[i].Add(&s.Info.Reserves[i], &input.Amount)
		}
		if s.Info.Tokens[i] == output.Token {
			// may go below zero; validateAmountOut reads it as two's complement
			s.Info.Reserves[i].Sub(&s.Info.Reserves[i], &output.Amount)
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
func getAmountIn(amountOut, iReserveIn, iReserveOut *uint256.Int) *uint256.Int {
	// Using the swap formula: (AmountOut * iReserveX) / (iReserveY - AmountOut), callers bound amountOut < iReserveY
	var den uint256.Int
	den.Sub(iReserveOut, amountOut)
	return big256.MulDivDown(new(uint256.Int), amountOut, iReserveIn, &den)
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
func swapRoutingOut(t, x, y, x2, y2 *uint256.Int) (*uint256.Int, bool) {
	var xyRoot, x2y2Root uint256.Int
	for _, r := range []struct{ root, a, b *uint256.Int }{{&xyRoot, x, y}, {&x2y2Root, x2, y2}} {
		if _, o := r.root.MulOverflow(r.a, r.b); o {
			return nil, false
		}
		if _, o := r.root.MulOverflow(r.root, u1e18); o {
			return nil, false
		}
		r.root.Sqrt(r.root)
	}

	var pos, tmp, neg, denominator uint256.Int
	if _, o := pos.MulOverflow(t, &xyRoot); o {
		return nil, false
	} else if _, o = tmp.MulOverflow(y, &x2y2Root); o {
		return nil, false
	} else if _, o = pos.AddOverflow(&pos, &tmp); o {
		return nil, false
	} else if _, o = neg.MulOverflow(y2, &xyRoot); o {
		return nil, false
	}
	if denominator.Add(&xyRoot, &x2y2Root).IsZero() {
		return nil, false
	}
	// a <= 0 routes everything through the debt pool, so a negative numerator is reported as 0
	if pos.Lt(&neg) {
		return new(uint256.Int), true
	}
	pos.Sub(&pos, &neg)
	return pos.Div(&pos, &denominator), true
}

func subLimit(l *TokenLimit, amount *uint256.Int) {
	// may go below zero (two's complement), see getExpandedLimit
	l.Available = new(uint256.Int).Sub(l.Available, amount)
	l.ExpandsTo = new(uint256.Int).Sub(l.ExpandsTo, amount)
}

// applyLegacyDelta is the approximate reserve shift used when raw Liquidity balances are not tracked
// (synthetic fixtures): imaginary reserves move by the same adjusted delta as the real reserves.
func applyLegacyDelta(swap0To1 bool, deposit, payback, outCol, outDebt *uint256.Int, colRes *CollateralReserves, debtRes *DebtReserves) {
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
	amountOut *uint256.Int,
	colReserves CollateralReserves,
	debtReserves DebtReserves,
	inDecimals, outDecimals int64,
	currentLimits DexLimits,
	centerPrice *uint256.Int,
	syncTime int64,
) (*uint256.Int, error) {
	var (
		colIReserveIn, colIReserveOut, debtIReserveIn, debtIReserveOut *uint256.Int
		colReserveIn, colReserveOut, debtReserveIn, debtReserveOut     *uint256.Int
		borrowable, withdrawable                                       *uint256.Int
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

	var a *uint256.Int
	if colPoolEnabled && debtPoolEnabled {
		var ok bool
		if a, ok = swapRoutingOut(amountOut, colIReserveIn, colIReserveOut, debtIReserveIn, debtIReserveOut); !ok {
			return nil, ErrReservesMathPanic
		}
	} else if debtPoolEnabled {
		a = new(uint256.Int) // Route from debt pool
	} else if colPoolEnabled {
		a = new(uint256.Int).AddUint64(amountOut, 1) // Route from collateral pool
	} else {
		return nil, errors.New("no pools are enabled")
	}

	amountInCollateral, amountOutCollateral := new(uint256.Int), new(uint256.Int)
	amountInDebt, amountOutDebt := new(uint256.Int), new(uint256.Int)

	triggerUpdateDebtReserves := false
	triggerUpdateColReserves := false

	if a.IsZero() {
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
	if !amountInDebt.IsZero() {
		tokenInDebt := debtReserves.Token1Debt
		if swap0To1 {
			tokenInDebt = debtReserves.Token0Debt
		}
		if tokenInDebt != nil && (tokenInDebt.Sign() < 0 || amountInDebt.Gt(tokenInDebt)) {
			return nil, ErrPaybackExceedsDebt
		}
	}

	// a limit below zero rejects every amount, zero included
	if borrowable.Sign() < 0 || amountOutDebt.Gt(borrowable) {
		return nil, ErrInsufficientBorrowable
	}

	if withdrawable.Sign() < 0 || amountOutCollateral.Gt(withdrawable) {
		return nil, ErrInsufficientWithdrawable
	}

	if !amountInCollateral.IsZero() &&
		!verifyReservesU(swap0To1, colReserveIn, colReserveOut, amountInCollateral, amountOutCollateral, centerPrice) {
		return nil, ErrVerifyReservesRatiosInvalid
	}
	if !amountInDebt.IsZero() &&
		!verifyReservesU(swap0To1, debtReserveIn, debtReserveOut, amountInDebt, amountOutDebt, centerPrice) {
		return nil, ErrVerifyReservesRatiosInvalid
	}

	// from whatever pool higher amount of swap is routing we are taking that as final price,
	// does not matter much because both pools final price should be same
	var oldPrice, newPrice uint256.Int
	var ok bool
	if amountOutCollateral.Gt(amountOutDebt) {
		// new pool price from col pool
		oldPrice, newPrice, ok = poolNewPrice(swap0To1, colIReserveIn, colIReserveOut, amountInCollateral, amountOutCollateral)
	} else {
		// new pool price from debt pool
		oldPrice, newPrice, ok = poolNewPrice(swap0To1, debtIReserveIn, debtIReserveOut, amountInDebt, amountOutDebt)
	}
	if !ok {
		return nil, ErrReservesMathPanic
	}
	// if price diff is > 5% then swap would revert.
	if err := priceBoundCheck(&oldPrice, &newPrice); err != nil {
		return nil, err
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
	amountOut *uint256.Int,
	colReserves CollateralReserves,
	debtReserves DebtReserves,
	inDecimals int64,
	outDecimals int64,
	currentLimits DexLimits,
	centerPrice *uint256.Int,
	syncTime int64,
) (*uint256.Int, error) {
	amountIn, err := swapOutAdjusted(swap0To1, toAdjustedAmount(amountOut, outDecimals), colReserves, debtReserves,
		inDecimals, outDecimals, currentLimits, centerPrice, syncTime)
	if err != nil {
		return nil, err
	}

	return amountIn, nil
}

// Calculates the currently available swappable amount for a token limit considering expansion since last syncTime.
// Limits can go below zero after a swap (two's complement); the result keeps that sign.
func getExpandedLimit(syncTime int64, limit TokenLimit) *uint256.Int {
	currentTime := time.Now().Unix() // get current time in seconds
	elapsedTime := currentTime - syncTime

	if elapsedTime < 10 {
		// if almost no time has elapsed, return available amount
		return limit.Available
	} else if elapsedTime >= int64(limit.ExpandDuration.Uint64()) {
		// if duration has passed, return max amount
		return limit.ExpandsTo
	}

	// floor((expandsTo - available) * elapsed / duration) + available, signed
	var delta, rem, elapsed uint256.Int
	delta.Sub(limit.ExpandsTo, limit.Available)
	negative := delta.Sign() < 0
	if negative {
		delta.Neg(&delta)
	}
	delta.Mul(&delta, elapsed.SetUint64(uint64(elapsedTime)))
	delta.DivMod(&delta, limit.ExpandDuration, &rem)
	if negative {
		if !rem.IsZero() {
			delta.AddUint64(&delta, 1)
		}
		delta.Neg(&delta)
	}
	return delta.Add(&delta, limit.Available)
}

func updateCollateralReservesAndLimits(swap0To1 bool, amountIn, amountOut *uint256.Int, colReserves CollateralReserves,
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

func updateDebtReservesAndLimits(swap0To1 bool, amountIn, amountOut *uint256.Int, debtReserves DebtReserves,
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

// toAdjustedAmount scales to 1e12 decimals. A value below zero (a spent limit) is returned as is:
// flooring it keeps it below zero, and only its sign is read.
func toAdjustedAmount(amount *uint256.Int, decimals int64) *uint256.Int {
	if amount.Sign() < 0 {
		return new(uint256.Int).Set(amount)
	}
	r := toAdjustU(amount, decimals)
	return &r
}

func fromAdjustedAmount(adjustedAmount *uint256.Int, decimals int64) *uint256.Int {
	r := fromAdjustU(adjustedAmount, decimals)
	return &r
}
