package shared

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type (
	Metadata struct {
		LastCreatedAtTimestamp uint64 `json:"lastCreatedAtTimestamp"`
	}

	Token struct {
		Address  string `json:"id"`
		Name     string `json:"name"`
		Symbol   string `json:"symbol"`
		Decimals string `json:"decimals"`
	}

	SubgraphPool struct {
		ID                 string `json:"id"`
		BaseToken          Token  `json:"baseToken"`
		QuoteToken         Token  `json:"quoteToken"`
		BaseLpToken        Token  `json:"baseLpToken"`
		I                  string `json:"i"`
		K                  string `json:"k"`
		LpFeeRate          string `json:"lpFeeRate"`
		MtFeeRate          string `json:"mtFeeRate"`
		BaseReserve        string `json:"baseReserve"`
		QuoteReserve       string `json:"quoteReserve"`
		IsTradeAllowed     bool   `json:"isTradeAllowed"`
		Type               string `json:"type"`
		CreatedAtTimestamp string `json:"createdAtTimestamp"`
	}

	StaticExtra struct {
		PoolId           string `json:"poolId,omitempty"`
		LpToken          string `json:"lpToken,omitempty"`
		Type             string `json:"type"`
		DodoV1SellHelper string `json:"dodoV1SellHelper,omitempty"`
	}
)

// V1 pool
type (
	V1TargetReserve struct {
		BaseTarget  *uint256.Int `json:"baseTarget"`
		QuoteTarget *uint256.Int `json:"quoteTarget"`
	}

	V1Extra struct {
		B              *uint256.Int `json:"B"`
		Q              *uint256.Int `json:"Q"`
		B0             *uint256.Int `json:"B0"`
		Q0             *uint256.Int `json:"Q0"`
		RStatus        int          `json:"rStatus"`
		OraclePrice    *uint256.Int `json:"oraclePrice"`
		K              *uint256.Int `json:"k"`
		MtFeeRate      *uint256.Int `json:"mtFeeRate"`
		LpFeeRate      *uint256.Int `json:"lpFeeRate"`
		TradeAllowed   bool         `json:"tradeAllowed"`
		SellingAllowed bool         `json:"sellingAllowed"`
		BuyingAllowed  bool         `json:"buyingAllowed"`
		Swappable      bool         `json:"swappable"`
	}
)

// V2 pool
type (
	V2PMMState struct {
		I  *uint256.Int `json:"i"`
		K  *uint256.Int `json:"K"`
		B  *uint256.Int `json:"B"`
		Q  *uint256.Int `json:"Q"`
		B0 *uint256.Int `json:"B0"`
		Q0 *uint256.Int `json:"Q0"`
		R  *uint256.Int `json:"R"`
	}

	V2FeeRate struct {
		MtFeeRate *uint256.Int `json:"mtFeeRate"`
		LpFeeRate *uint256.Int `json:"lpFeeRate"`
	}

	V2Extra struct {
		I                  *uint256.Int `json:"i"`
		K                  *uint256.Int `json:"K"`
		B                  *uint256.Int `json:"B"`
		Q                  *uint256.Int `json:"Q"`
		B0                 *uint256.Int `json:"B0"`
		Q0                 *uint256.Int `json:"Q0"`
		R                  *uint256.Int `json:"R"`
		MtFeeRate          *uint256.Int `json:"mtFeeRate"`
		LpFeeRate          *uint256.Int `json:"lpFeeRate"`
		MinBaseSwapAmount  *uint256.Int `json:"mB,omitempty"`
		MinQuoteSwapAmount *uint256.Int `json:"mQ,omitempty"`
		BaseBalance        *uint256.Int `json:"bB,omitempty"`
		QuoteBalance       *uint256.Int `json:"qB,omitempty"`
		// MtFeeBase and MtFeeQuote are a GSP's accrued maintainer fees (_MT_FEE_BASE_, _MT_FEE_QUOTE_), which it
		// keeps in the pool, out of its reserves.
		MtFeeBase  *uint256.Int `json:"mfB,omitempty"`
		MtFeeQuote *uint256.Int `json:"mfQ,omitempty"`
	}

	V2Meta struct {
		Type        string `json:"type"`
		BaseToken   string `json:"baseToken"`
		QuoteToken  string `json:"quoteToken"`
		BlockNumber uint64 `json:"blockNumber"`
	}

	V2Gas struct {
		SellBase  int64
		SellQuote int64
	}

	// V2SwapInfo is what a DODO V2 sellBase/sellQuote quote leaves for UpdateBalance besides the amounts.
	V2SwapInfo struct {
		// PayAmount is the amount the contract swaps: balance - reserve, i.e. the user's amount plus the
		// unsynced surplus of the token sold.
		PayAmount *uint256.Int `json:"payAmount"`
		// MtFee leaves the pool with the receive amount; the lp fee stays in the pool.
		MtFee *uint256.Int `json:"mtFee"`
		// NewR is the R state after the swap. DPP and DSP store it, and the target of the token sold
		// (NewTarget, the adjusted target before the swap), only when it differs from R.
		NewR      libv2.RState `json:"newR"`
		NewTarget *uint256.Int `json:"newTarget"`
	}
)

// V2Unsynced is a pool's unsynced balances, balanceOf - reserve per token (0: base, 1: quote), as a surplus or a
// deficit. The contract takes balanceOf - reserve of the token sold as the input, and a swap then sets both reserves
// to the balances. A GSP takes balanceOf - accrued mt fee - reserve and sets its reserves net of its fees. The zero
// value is a synced pool.
type V2Unsynced struct {
	Surplus [2]uint256.Int
	Deficit [2]uint256.Int
}

// Unsynced returns the unsynced balances of the pool; none for a token whose balance was not read.
func (e V2Extra) Unsynced() V2Unsynced {
	var u V2Unsynced
	u.set(0, e.BaseBalance, e.B, e.MtFeeBase)
	u.set(1, e.QuoteBalance, e.Q, e.MtFeeQuote)
	return u
}

// set sets the surplus or deficit of token i: balance - (reserve + fee), fee being the accrued mt fee of a GSP.
func (u *V2Unsynced) set(i int, balance, reserve, fee *uint256.Int) {
	if balance == nil || reserve == nil {
		return
	}
	var held uint256.Int
	held.Set(reserve)
	if fee != nil {
		if _, overflow := held.AddOverflow(&held, fee); overflow { // cannot happen on chain: both fit in its balance
			return
		}
	}
	if balance.Gt(&held) {
		u.Surplus[i].Sub(balance, &held)
	} else {
		u.Deficit[i].Sub(&held, balance)
	}
}

// PayAmount is the input the contract takes when amount of token in is sent: amount + surplus - deficit. It fails
// where the contract's balanceOf - reserve underflows (reverts) or is zero.
func (u *V2Unsynced) PayAmount(in int, amount *uint256.Int) (*uint256.Int, error) {
	if amount.Cmp(&u.Deficit[in]) <= 0 {
		return nil, ErrBalanceBelowReserve
	}
	pay, overflow := new(uint256.Int).AddOverflow(amount, &u.Surplus[in])
	if overflow {
		return nil, ErrBalanceBelowReserve
	}
	return pay.Sub(pay, &u.Deficit[in]), nil
}

// CheckOut fails when the pool's balance of token out (reserve + surplus - deficit) cannot cover receive + mtFee:
// the contract's transfer out (or, in a GSP, its reserve update) would revert. Pricing can exceed the reserve: at
// R = ONE it prices against the target, which sync() leaves above a reserve that rebased down.
//
// A GSP whose balance is below its accrued fee has a deficit above its reserve: balanceOf - _MT_FEE_* reverts, so
// it pays nothing out.
func (u *V2Unsynced) CheckOut(out int, reserve, receive, mtFee *uint256.Int) error {
	var need, balance uint256.Int
	need.Add(receive, mtFee)
	balance.Add(reserve, &u.Surplus[out])
	if u.Deficit[out].Gt(&balance) {
		return ErrBalanceBelowReserve
	}
	balance.Sub(&balance, &u.Deficit[out])
	if need.Gt(&balance) {
		return ErrBalanceBelowReserve
	}
	return nil
}

// CheckSwap fails where the contract's swap reverts after pricing: CheckOut, or OVERFLOW where it stores a reserve
// after the swap (_setReserve) or, on an R change, the new target (newTarget non-nil) above uint112. The reserve of
// token in becomes reserveIn + pay, of token out OutReserve.
func (u *V2Unsynced) CheckSwap(out int, reserveIn, reserveOut, pay, receive, mtFee, newTarget *uint256.Int) error {
	if err := u.CheckOut(out, reserveOut, receive, mtFee); err != nil {
		return err
	}
	var v, need uint256.Int
	if _, overflow := v.AddOverflow(reserveIn, pay); overflow || v.Gt(big256.UMaxU112) {
		return ErrReserveOverflow
	}
	need.Add(receive, mtFee)
	v.Add(reserveOut, &u.Surplus[out])
	v.Sub(&v, &u.Deficit[out])
	if v.Sub(&v, &need).Gt(big256.UMaxU112) || newTarget != nil && newTarget.Gt(big256.UMaxU112) {
		return ErrReserveOverflow
	}
	return nil
}

// OutReserve is the reserve of token out after a swap: reserve + surplus - deficit (the balance, net of a GSP's
// accrued fees) less receive + mtFee (a GSP keeps mtFee, but adds it to its accrued fees, out of its reserve).
func (u *V2Unsynced) OutReserve(out int, reserve, receive, mtFee *uint256.Int) *uint256.Int {
	r := new(uint256.Int).Add(reserve, &u.Surplus[out])
	r.Sub(r, &u.Deficit[out])
	return r.Sub(r, new(uint256.Int).Add(receive, mtFee))
}
