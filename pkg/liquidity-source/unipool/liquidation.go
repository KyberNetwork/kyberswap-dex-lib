package unipool

import (
	"math"

	"github.com/holiman/uint256"
)

// What UniPoolPairSwap.swap does before pricing: State.updateState, then Liquidate.liquidateUntilStable. Every
// swap reads the reserves, virtual reserves and totalBorrowed these leave.

// Indices of the four virtual reserves in pairState.vr.
const (
	vr0In = iota
	vr0Out
	vr1In
	vr1Out
)

// noTick is type(int16).max: the lowest tick of a side without loans, and "nothing liquidated".
const noTick = math.MaxInt16

// loanTick is a populated tick of one loan side: its bit is set in the pair's tick bitmap.
type loanTick struct {
	Tick int16
	// TickData.loans and TickData.amount (the principal) of the tick's current version
	Loans, Amount uint256.Int
	// the vault shares of the tick: vault.getTickShares(calcTickHash(tick, version, collateral, pair))
	Shares uint256.Int
}

// lendingSide is the loan book of one side: side s holds the loans of token s, collateralised in the other token.
type lendingSide struct {
	// stored interest multiplier (TokenStorage.interestMultiplier), projected to the swap time by updateState
	InterestMultiplier uint256.Int
	TotalLoans         uint256.Int
	Params             interestParams
	// TokenStorage.lowestTick: no populated tick lies below it
	LowestTick int16
	// calcPriceAtTick(LowestTick), what pending compares the trigger price with; 0 for a LowestTick out of
	// TickMath's range. setLowestTick sets both.
	LowestPrice uint256.Int
	// the populated ticks, ascending. Liquidation removes a prefix; the elements are never written in place.
	Ticks []loanTick
}

// setLowestTick sets the lowest tick of the side and its price.
func (side *lendingSide) setLowestTick(tick int16) error {
	side.LowestTick = tick
	if tick < minTick || tick > maxTick {
		side.LowestPrice.Clear()
		return nil
	}
	return calcPriceAtTick(&side.LowestPrice, int(tick))
}

// vaultAsset is the vault's record of one collateral asset (shared by every pair of the chain) and the Aave
// state its withdrawals read.
type vaultAsset struct {
	TotalBalance, TotalShares uint256.Int
	IsIdle                    bool
	// vault.getAaveTokenSupport: supported = listed, not frozen, not paused and not forced idle
	AaveSupported, AavePaused bool
	// Aave reserve data: getReserveNormalizedIncome projects liquidityIndex at currentLiquidityRate
	LiquidityIndex, LiquidityRate uint256.Int
	AaveUpdatedAt                 uint64
	// aToken.scaledBalanceOf(vault): what Aave pays on a withdrawal of the whole balance
	ScaledBalance uint256.Int
	// Aave getVirtualUnderlyingBalance: the most an Aave withdrawal can take
	AaveLiquidity uint256.Int
}

// pairState is the pair storage a swap reads, with the vault and Aave records its liquidations change.
type pairState struct {
	reserve       [2]uint256.Int
	vr            [4]uint256.Int
	totalBorrowed [2]uint256.Int
	side          [2]lendingSide
	// vault[i] is the asset of token i, the collateral of the loans of side 1-i
	vault [2]vaultAsset

	// updateState values, fixed for the whole UniPoolPairLiquidate.liquidateUntilStable
	multiplier [2]uint256.Int
	yieldAcc   [2]uint256.Int

	// ticks liquidated so far, both sides and every pass
	liquidatedTicks int
}

// normalizedIncome ports Aave ReserveLogic.getNormalizedIncome at time now: the stored index when the reserve
// was updated at now, else rayMul(RAY + rate * elapsed / YEAR, index), rounded half up.
func (a *vaultAsset) normalizedIncome(z *uint256.Int, now uint64) error {
	if now <= a.AaveUpdatedAt {
		z.Set(&a.LiquidityIndex)
		return nil
	}
	var lin uint256.Int
	if _, overflow := lin.MulOverflow(&a.LiquidityRate, uint256.NewInt(now-a.AaveUpdatedAt)); overflow {
		return errArithmetic
	}
	lin.Div(&lin, yearU).Add(&lin, rayU)
	return rayMul(z, &lin, &a.LiquidityIndex)
}

// yieldAccumulator ports UniPoolVault.getYieldAccumulator.
func (a *vaultAsset) yieldAccumulator(z *uint256.Int, now uint64) error {
	if a.TotalShares.IsZero() {
		z.Set(rayU)
		return nil
	}
	var totalAssets uint256.Int
	if a.IsIdle {
		totalAssets.Set(&a.TotalBalance)
	} else {
		var index uint256.Int
		if err := a.normalizedIncome(&index, now); err != nil {
			return err
		}
		if err := rayMulFloor(&totalAssets, &a.TotalBalance, &index); err != nil {
			return err
		}
	}
	return rayDivFloor(z, &totalAssets, &a.TotalShares)
}

// migrate is AaveAssetSupport.migrateAsset of UniPoolVault._checkTokenStatus.
func (a *vaultAsset) migrate() bool {
	return !a.TotalShares.IsZero() && a.IsIdle == a.AaveSupported
}

// redeem ports UniPoolVault._calcWithdrawalAmount and _previewRedeem on a context.
func redeem(amount, shares, totalBalance, totalShares, totalAssets, index *uint256.Int, isIdle bool) (bool, error) {
	if shares.Eq(totalShares) {
		amount.Set(totalAssets)
		return true, nil
	}
	if isIdle {
		return false, fullMulDiv(amount, shares, totalAssets, totalShares)
	}
	var scaled uint256.Int
	if err := fullMulDiv(&scaled, shares, totalBalance, totalShares); err != nil {
		return false, err
	}
	return false, rayMulFloor(amount, &scaled, index)
}

// previewWithdraw ports UniPoolVault.previewWithdrawTick, with _computeWithdrawContext: what the executor's
// getReservesAndFees credits for a tick, each tick on the vault state as it is.
func (a *vaultAsset) previewWithdraw(amount, shares *uint256.Int, now uint64) error {
	totalBalance, totalAssets := a.TotalBalance, a.TotalBalance
	var index uint256.Int
	isIdle := a.IsIdle
	if !isIdle {
		if err := a.normalizedIncome(&index, now); err != nil {
			return err
		}
		if err := rayMulFloor(&totalAssets, &a.TotalBalance, &index); err != nil {
			return err
		}
		if a.migrate() {
			// the real withdrawal first moves the asset out of Aave, then withdraws it as idle
			totalBalance, isIdle = totalAssets, true
		}
	}
	_, err := redeem(amount, shares, &totalBalance, &a.TotalShares, &totalAssets, &index, isIdle)
	return err
}

// withdraw ports UniPoolVault.withdrawTick with _migratePreAction, _migratePostAction and _handleMigration: it
// updates the asset record and Aave balances and returns the amount the pair receives.
func (a *vaultAsset) withdraw(received, shares *uint256.Int, now uint64) error {
	if shares.IsZero() {
		return ErrVaultInvalidTick
	}
	// _checkTokenStatus runs once, before the pre-action migration
	migrate, supported := a.migrate(), a.AaveSupported

	var index uint256.Int
	isIdle := a.IsIdle
	if migrate && !supported {
		// _handleMigration out of Aave: withdraw everything to the vault, then operate as idle
		if a.AavePaused {
			return ErrVaultAssetIsPaused
		}
		if err := a.normalizedIncome(&index, now); err != nil {
			return err
		}
		if index.IsZero() {
			return ErrVaultNoLiquidityIndex
		}
		var migrated, paid uint256.Int
		if err := rayMulFloor(&migrated, &a.TotalBalance, &index); err != nil {
			return err
		}
		if err := a.aaveWithdrawAll(&paid, &index); err != nil {
			return err
		}
		a.TotalBalance.Set(&migrated)
		a.IsIdle, isIdle = true, true
	} else {
		if a.TotalShares.IsZero() {
			isIdle = !supported
		}
		if !isIdle {
			if err := a.normalizedIncome(&index, now); err != nil {
				return err
			}
		}
	}

	var totalAssets, amount uint256.Int
	if isIdle {
		totalAssets.Set(&a.TotalBalance)
	} else if err := rayMulFloor(&totalAssets, &a.TotalBalance, &index); err != nil {
		return err
	}
	withdrawAll, err := redeem(&amount, shares, &a.TotalBalance, &a.TotalShares, &totalAssets, &index, isIdle)
	if err != nil {
		return err
	}

	if err := subChecked(&a.TotalShares, &a.TotalShares, shares); err != nil {
		return err
	}
	if isIdle {
		if err := subChecked(&a.TotalBalance, &a.TotalBalance, &amount); err != nil {
			return err
		}
		// the vault transfers its idle tokens: the pair receives amount
		received.Set(&amount)
	} else {
		var burnt uint256.Int
		if err := rayDivCeil(&burnt, &amount, &index); err != nil {
			return err
		}
		if err := subChecked(&a.TotalBalance, &a.TotalBalance, &burnt); err != nil {
			return err
		}
		if withdrawAll {
			// aave.withdraw(type(uint256).max): Aave pays the vault's whole aToken balance
			if err := a.aaveWithdrawAll(received, &index); err != nil {
				return err
			}
		} else if err := a.aaveWithdraw(&amount, &index); err != nil {
			return err
		} else {
			received.Set(&amount)
		}
	}

	if migrate && supported {
		// _handleMigration into Aave of the idle balance left
		if index.IsZero() {
			if err := a.normalizedIncome(&index, now); err != nil {
				return err
			}
		}
		if index.IsZero() {
			return ErrVaultNoLiquidityIndex
		}
		if !a.TotalBalance.IsZero() {
			var scaled uint256.Int
			if err := rayDivFloor(&scaled, &a.TotalBalance, &index); err != nil {
				return err
			}
			a.ScaledBalance.Add(&a.ScaledBalance, &scaled)
			a.AaveLiquidity.Add(&a.AaveLiquidity, &a.TotalBalance)
			a.TotalBalance.Set(&scaled)
			a.IsIdle = false
		}
	}
	return nil
}

// aaveWithdraw is aave.withdraw(asset, amount, to) for amount < the vault's balance: it burns
// ceil(amount / index) scaled aTokens and takes amount from the reserve's liquidity.
func (a *vaultAsset) aaveWithdraw(amount, index *uint256.Int) error {
	var balance, burnt uint256.Int
	if err := rayMulFloor(&balance, &a.ScaledBalance, index); err != nil {
		return err
	}
	if amount.Gt(&balance) {
		return ErrAaveInsufficientBalance
	}
	if err := rayDivCeil(&burnt, amount, index); err != nil {
		return err
	}
	if err := subChecked(&a.ScaledBalance, &a.ScaledBalance, &burnt); err != nil {
		return err
	}
	if amount.Gt(&a.AaveLiquidity) {
		return ErrAaveInsufficientLiquidity
	}
	a.AaveLiquidity.Sub(&a.AaveLiquidity, amount)
	return nil
}

// aaveWithdrawAll is aave.withdraw(asset, type(uint256).max, to): it pays floor(scaledBalance * index) and
// burns the whole scaled balance.
func (a *vaultAsset) aaveWithdrawAll(paid, index *uint256.Int) error {
	if err := rayMulFloor(paid, &a.ScaledBalance, index); err != nil {
		return err
	}
	if paid.Gt(&a.AaveLiquidity) {
		return ErrAaveInsufficientLiquidity
	}
	a.AaveLiquidity.Sub(&a.AaveLiquidity, paid)
	a.ScaledBalance.Clear()
	return nil
}

// currentTick ports UniPoolPairLiquidate._calcCurrentTick: the tick of the price of side s's collateral in its
// borrowed token, on the reserves a pump of the borrowed token does not move.
func (st *pairState) currentTick(s int, reserve *[2]uint256.Int) (int, error) {
	var price uint256.Int
	if err := st.triggerPrice(&price, s, reserve); err != nil {
		return 0, err
	}
	return calcTickAtPriceDown(&price)
}

// triggerPrice is the price currentTick converts to a tick: State.calcPrice(..., roundUp = true) of the
// collateral in the borrowed token, then the fullMulDiv by the interest multiplier over the yield accumulator
// of Ticks.calcTickAtPrice(..., roundUp = false).
func (st *pairState) triggerPrice(price *uint256.Int, s int, reserve *[2]uint256.Int) error {
	borrowedIn, collateralOut := vr0In, vr1Out
	if s == 1 {
		borrowedIn, collateralOut = vr1In, vr0Out
	}
	tokenReserve := max256(&st.vr[borrowedIn], &reserve[s])
	collateralReserve := min256(&st.vr[collateralOut], &reserve[1-s])
	if err := mulDivUp(price, collateralReserve, rayU, tokenReserve); err != nil {
		return err
	}
	return fullMulDiv(price, price, &st.multiplier[s], &st.yieldAcc[s])
}

// liquidationEffects is UniPoolPairLiquidate.LiquidationEffects.
type liquidationEffects struct {
	loans, amount, collateral uint256.Int
	ticks                     int
}

// liquidateSide ports UniPoolPairLiquidate.processLiquidation when execute is set, and computeLiquidation
// otherwise: it liquidates the ticks of side s at or below the current tick, and returns false when the side is
// skipped before the effects are applied.
func (st *pairState) liquidateSide(s int, reserve *[2]uint256.Int, now uint64, execute bool,
	eff *liquidationEffects) (bool, error) {
	side := &st.side[s]
	if side.TotalLoans.IsZero() {
		return false, nil
	}
	current, err := st.currentTick(s, reserve)
	if err != nil {
		return false, err
	}
	if int(side.LowestTick) > current {
		return false, nil
	}
	// the bitmap search returns the populated ticks from lowestTick up: a prefix of the ascending list
	vault := &st.vault[1-s]
	var collateral uint256.Int
	for _, t := range side.Ticks {
		if int(t.Tick) > current {
			break
		}
		if execute {
			err = vault.withdraw(&collateral, &t.Shares, now)
		} else {
			err = vault.previewWithdraw(&collateral, &t.Shares, now)
		}
		if err != nil {
			return false, err
		}
		if err = checkU128(&collateral); err != nil {
			return false, err
		}
		if _, overflow := eff.loans.AddOverflow(&eff.loans, &t.Loans); overflow {
			return false, errArithmetic
		}
		if err = addU128(&eff.amount, &eff.amount, &t.Amount); err != nil {
			return false, err
		}
		if err = addU128(&eff.collateral, &eff.collateral, &collateral); err != nil {
			return false, err
		}
		eff.ticks++
	}
	return true, st.applyEffects(s, reserve, eff)
}

// applyEffects ports UniPoolPairLiquidate._updateStateAndResult: the borrowed reserve loses the principal, the
// collateral reserve gains the collateral, and the virtual reserves on the side of the move scale with them
// unless they equal their reserve.
func (st *pairState) applyEffects(s int, reserve *[2]uint256.Int, eff *liquidationEffects) error {
	borrowedOut, collateralIn := vr0Out, vr1In
	if s == 1 {
		borrowedOut, collateralIn = vr1Out, vr0In
	}
	var t uint256.Int
	if vr := &st.vr[borrowedOut]; !vr.Eq(&reserve[s]) {
		// rounded down, so VRout does not reach 0 while the reserve does not
		if err := mulDiv(&t, vr, &eff.amount, &reserve[s]); err != nil {
			return err
		}
		if err := checkU128(&t); err != nil {
			return err
		}
		if err := subChecked(vr, vr, &t); err != nil {
			return err
		}
	}
	if vr := &st.vr[collateralIn]; !vr.Eq(&reserve[1-s]) {
		if err := mulDivUp(&t, vr, &eff.collateral, &reserve[1-s]); err != nil {
			return err
		}
		if err := checkU128(&t); err != nil {
			return err
		}
		if err := addU128(vr, vr, &t); err != nil {
			return err
		}
	}
	if err := subChecked(&reserve[s], &reserve[s], &eff.amount); err != nil {
		return err
	}
	return addU128(&reserve[1-s], &reserve[1-s], &eff.collateral)
}

// liquidatePass ports one UniPoolPairLiquidate.liquidate(type(uint256).max, state) when execute is set, or the
// two computeLiquidation of UniPoolPairGetters.previewLiquidation otherwise. Side 0 runs first and side 1 sees its
// effects. With execute, the pass then writes the storage of updateLiquidationStorage. It returns the number of
// ticks liquidated.
func (st *pairState) liquidatePass(now uint64, execute bool) (int, error) {
	reserve := st.reserve
	var eff [2]liquidationEffects
	for s := range 2 {
		if _, err := st.liquidateSide(s, &reserve, now, execute, &eff[s]); err != nil {
			return 0, err
		}
	}
	n := eff[0].ticks + eff[1].ticks
	if !execute {
		st.reserve = reserve
		return n, nil
	}
	for s := range 2 {
		if eff[s].ticks == 0 {
			continue
		}
		side := &st.side[s]
		if err := subChecked(&side.TotalLoans, &side.TotalLoans, &eff[s].loans); err != nil {
			return 0, err
		}
		if err := subChecked(&st.totalBorrowed[s], &st.totalBorrowed[s], &eff[s].amount); err != nil {
			return 0, err
		}
		side.Ticks = side.Ticks[eff[s].ticks:]
		// State.findLowestTick(bitmap, lastLiquidatedTick): every tick left is above the last one liquidated
		lowest := int16(noTick)
		if len(side.Ticks) > 0 {
			lowest = side.Ticks[0].Tick
		}
		if err := side.setLowestTick(lowest); err != nil {
			return 0, err
		}
		st.reserve = reserve
	}
	st.liquidatedTicks += n
	return n, nil
}

// liquidateUntilStable ports UniPoolPairLiquidate.liquidateUntilStable.
func (st *pairState) liquidateUntilStable(now uint64) error {
	for {
		n, err := st.liquidatePass(now, true)
		if err != nil || n == 0 {
			return err
		}
	}
}

// pending reports whether a liquidation pass would do anything on st: a side with loans whose lowest tick is at
// or below its current tick. It returns the error of a trigger the pair cannot compute (that swap reverts).
//
// TickMath.calcTickAtPrice(price, Down) is the largest tick t with calcPriceAtTick(t) <= price, for any price it
// accepts: the lnWad estimate is within one tick and the two exact comparisons that follow settle it (checked
// against the deployed pair at every calcPriceAtTick(t), calcPriceAtTick(t) - 1 and midpoint). So the lowest tick
// is at or below the current tick iff its price, stored with it, is at most the trigger price: no lnWad, and no
// expWad on the quote path.
func (st *pairState) pending() (bool, error) {
	var price uint256.Int
	for s := range 2 {
		side := &st.side[s]
		if side.TotalLoans.IsZero() {
			continue
		}
		if err := st.triggerPrice(&price, s, &st.reserve); err != nil {
			return false, err
		}
		if price.Lt(minPriceU) || price.Gt(maxPriceU) {
			return false, ErrTickMathInvalidPrice
		}
		if side.LowestTick > maxTick {
			continue
		}
		if side.LowestTick < minTick {
			return true, nil
		}
		if !side.LowestPrice.Gt(&price) {
			return true, nil
		}
	}
	return false, nil
}
