package upshiftvaultv2

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// depositShares ports deposit() (previewDeposit returns shares = value*supply/valuation, where value
// is the amount in reference units), then _beforeDeposit's checks. asset is 0 for the reference
// asset, else 1-based in Assets. value is set to what the deposit adds to the valuation.
// value*supply is full-precision (MulDivDown), as the whitelist's mulDiv.
func (e *Extra) depositShares(res, value, amount *uint256.Int, asset int, now int64) error {
	if e.DepositsPaused {
		return ErrDepositsPaused
	}
	if e.SenderGated {
		return ErrSenderGated
	}
	if amount.IsZero() {
		return ErrZeroAmount
	}
	if e.Supply.IsZero() || e.Valuation.IsZero() {
		return ErrNoSupply
	}
	if err := e.checkOracles(now); err != nil {
		return err
	}
	var deposit uint256.Int // previewDeposit's amountInReferenceTokens
	if asset == 0 {
		deposit.Set(amount)
		value.Set(amount)
	} else {
		a := &e.Assets[asset-1]
		if !a.usable(now) {
			return ErrOracle
		}
		if err := a.toReference(&deposit, amount, e.RefDecimals); err != nil {
			return err
		}
		// The valuation converts the whole balance at once, so its floor differs from deposit's.
		var balance, before uint256.Int
		if _, overflow := balance.AddOverflow(a.Balance, amount); overflow {
			return ErrOverflow
		}
		if err := a.toReference(&before, a.Balance, e.RefDecimals); err != nil {
			return err
		}
		if err := a.toReference(value, &balance, e.RefDecimals); err != nil {
			return err
		}
		value.Sub(value, &before)
	}
	big256.MulDivDown(res, &deposit, e.Supply, e.Valuation)
	if res.IsZero() {
		return ErrInsufficientShr
	}
	if deposit.Gt(e.MaxDeposit) {
		return ErrMaxDeposit
	}
	var total uint256.Int
	if _, overflow := total.AddOverflow(&deposit, e.TotalAssets); overflow || total.Gt(e.DepositCap) {
		return ErrDepositCap
	}
	return nil
}

// checkOracles: the valuation prices every asset the vault holds, so one bad oracle among them
// reverts all deposits and redemptions.
func (e *Extra) checkOracles(now int64) error {
	for i := range e.Assets {
		if a := &e.Assets[i]; !a.Balance.IsZero() && !a.usable(now) {
			return ErrOracle
		}
	}
	return nil
}

// redeemAssets ports instantRedeem(): assets = shares*getTotalAssets()/supply (OZ mulDiv, floor),
// minus the bps fee, floored. The transfer then needs that much idle reference asset in the vault.
func (e *Extra) redeemAssets(assets, out, shares *uint256.Int, now int64) error {
	if err := e.checkOracles(now); err != nil {
		return err
	}
	r := e.Redeem
	switch {
	case r.Paused:
		return ErrWithdrawalsPaused
	case e.SenderGated:
		return ErrSenderGated
	case shares.IsZero():
		return ErrZeroAmount
	case e.Supply.IsZero():
		return ErrNoSupply
	case shares.Gt(e.Supply):
		return ErrInsufficientShr
	}
	big256.MulDivDown(assets, shares, e.TotalAssets, e.Supply)
	if assets.Gt(r.MaxAmount) {
		return ErrMaxWithdrawal
	}
	var fee uint256.Int
	if _, overflow := fee.MulOverflow(r.FeeBps, assets); overflow {
		return ErrOverflow
	}
	if _, underflow := out.SubOverflow(assets, fee.Div(&fee, big256.UBasisPoint)); underflow {
		return ErrOverflow
	}
	if out.IsZero() {
		return ErrAmountTooLow
	}
	if out.Gt(r.Idle) {
		return ErrIdleBalance
	}
	return nil
}

// Reserves reports what the vault can take or pay: LP value of the deposit headroom (min of
// maxDeposit and the cap), for the asset the idle balance if redemption is quoted, else the headroom,
// and for each other asset the headroom in its units.
func (e *Extra) Reserves() []uint256.Int {
	res := make([]uint256.Int, 2+len(e.Assets))
	var headroom uint256.Int
	if e.DepositCap.Gt(e.TotalAssets) {
		headroom.Sub(e.DepositCap, e.TotalAssets)
	}
	if headroom.Gt(e.MaxDeposit) {
		headroom.Set(e.MaxDeposit)
	}
	if !e.Valuation.IsZero() {
		big256.MulDivDown(&res[1], &headroom, e.Supply, e.Valuation)
	}
	for i := range e.Assets {
		e.Assets[i].fromReference(&res[2+i], &headroom, e.RefDecimals)
	}
	res[0] = headroom
	if r := e.Redeem; r != nil {
		if r.Paused {
			res[0].Clear()
		} else {
			res[0].Set(r.Idle)
		}
	}
	return res
}
