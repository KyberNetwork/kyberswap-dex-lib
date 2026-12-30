package upshiftvaultv2

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// depositShares ports deposit() for the reference asset (previewDeposit returns shares =
// amount*supply/valuation and the amount unchanged), then _beforeDeposit's checks.
// amount*supply is full-precision (MulDivDown); the whitelist's own mulDiv is unverified.
func (e *Extra) depositShares(res, amount *uint256.Int) error {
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
	big256.MulDivDown(res, amount, e.Supply, e.Valuation)
	if res.IsZero() {
		return ErrInsufficientShr
	}
	if amount.Gt(e.MaxDeposit) {
		return ErrMaxDeposit
	}
	var total uint256.Int
	if _, overflow := total.AddOverflow(amount, e.TotalAssets); overflow || total.Gt(e.DepositCap) {
		return ErrDepositCap
	}
	return nil
}

// redeemAssets ports instantRedeem(): assets = shares*getTotalAssets()/supply (OZ mulDiv, floor),
// minus the bps fee, floored. The transfer then needs that much idle reference asset in the vault.
func (e *Extra) redeemAssets(assets, out, shares *uint256.Int) error {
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

// Reserves reports what the vault can pay out: LP value of the deposit headroom (min of maxDeposit
// and the cap), and for the asset the idle balance if redemption is quoted, else the headroom.
func (e *Extra) Reserves() (asset, lp uint256.Int) {
	if e.DepositCap.Gt(e.TotalAssets) {
		asset.Sub(e.DepositCap, e.TotalAssets)
	}
	if asset.Gt(e.MaxDeposit) {
		asset.Set(e.MaxDeposit)
	}
	if !e.Valuation.IsZero() {
		big256.MulDivDown(&lp, &asset, e.Supply, e.Valuation)
	}
	if r := e.Redeem; r != nil {
		if r.Paused {
			asset.Clear()
		} else {
			asset.Set(r.Idle)
		}
	}
	return
}
